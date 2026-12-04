//go:build !router

package landev

import (
	"bytes"
	"compress/gzip"
	"context"
	"net/netip"
	"sync"
	"testing"

	"nmb/platform/linux/rtnl"
)

func gz(t testing.TB, s string) []byte {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	_, _ = z.Write([]byte(s))
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// T-G2-02: the bundled table loads and names a known prefix; a locally administered address
// is "random"; an unknown prefix has no vendor.
func TestBundledOUI(t *testing.T) {
	o := NewOUI(nil)
	if err := o.Err(); err != nil {
		t.Fatal(err)
	}
	if v := o.Vendor([6]byte{0xb8, 0x27, 0xeb, 1, 2, 3}); v != "Raspberry Pi Foundation" {
		t.Fatalf("vendor %q", v)
	}
	if v := o.Vendor([6]byte{0x52, 0x54, 0, 1, 2, 3}); v != VendorRandom {
		t.Fatalf("local address: %q", v)
	}
	if len(o.keys) < 30000 {
		t.Fatalf("table has %d rows", len(o.keys))
	}
}

// T-G2-03: a malformed or unsorted table is refused as a whole, never half used.
func TestOUIRefusesBadTable(t *testing.T) {
	for _, s := range []string{"B827EB\tA\nAAAAAA\tB\n", "B827E\tA\n", "zz27EB\tA\n", "B827EB\t\n"} {
		o := NewOUI(gz(t, s))
		if o.Err() == nil || o.Vendor([6]byte{0xb8, 0x27, 0xeb}) != "" {
			t.Fatalf("accepted %q", s)
		}
	}
	if NewOUI([]byte("not gzip")).Err() == nil {
		t.Fatal("accepted plain bytes")
	}
}

func FuzzOUITable(f *testing.F) {
	f.Add([]byte("B827EB\tRaspberry Pi Foundation\n"))
	f.Fuzz(func(t *testing.T, b []byte) { _ = NewOUI(gz(t, string(b))).Vendor([6]byte{0xb8, 0x27, 0xeb}) })
}

// T-G2-04: only seen neighbours of the LAN links are listed, sorted by address, with the
// lease name and a full address; names are cleaned and clipped.
func TestBuild(t *testing.T) {
	sc := Scope{Links: map[int32]string{2: "br-lan"}}
	ns := []rtnl.Neigh{
		{Link: 2, IP: netip.MustParseAddr("192.0.2.20"), MAC: [6]byte{0xb8, 0x27, 0xeb, 0, 0, 0x20}, HasLL: true, State: rtnl.NudStale},
		{Link: 2, IP: netip.MustParseAddr("192.0.2.3"), MAC: [6]byte{2, 0, 0, 0, 0, 3}, HasLL: true, State: rtnl.NudReachable},
		{Link: 2, IP: netip.MustParseAddr("192.0.2.4"), State: rtnl.NudFailed},
		{Link: 9, IP: netip.MustParseAddr("198.51.100.1"), MAC: [6]byte{2}, HasLL: true, State: rtnl.NudReachable},
	}
	names := map[netip.Addr]string{netip.MustParseAddr("192.0.2.20"): "pi\x07-kitchen"}
	l := Build(sc, ns, names, NewOUI(nil))
	if len(l.Devices) != 2 || l.Devices[0].IP != "192.0.2.3" || l.Devices[1].Name != "pi-kitchen" ||
		l.Devices[1].Source != "dhcp" || l.Devices[1].MAC != "b8:27:eb:00:00:20" || l.Devices[0].State != "reachable" {
		t.Fatalf("%+v", l)
	}
}

// T-G2-05: the scan touches only private IPv4 subnets of /22 or narrower, never the box's own,
// the first or the last address.
func TestTargets(t *testing.T) {
	a, nets, err := Targets(Scope{Subnets: []netip.Prefix{netip.MustParsePrefix("192.168.7.1/29"),
		netip.MustParsePrefix("10.0.0.1/8"), netip.MustParsePrefix("2001:db8::1/64"), netip.MustParsePrefix("192.0.2.1/24")}})
	if err != nil || len(nets) != 1 || nets[0] != "192.168.7.0/29" || len(a) != 5 || a[0].String() != "192.168.7.2" || a[4].String() != "192.168.7.6" {
		t.Fatalf("%v %v %v", a, nets, err)
	}
	if _, _, err := Targets(Scope{Subnets: []netip.Prefix{netip.MustParsePrefix("172.16.0.1/12")}}); err == nil {
		t.Fatal("a /12 was accepted")
	}
	a, _, _ = Targets(Scope{Subnets: []netip.Prefix{netip.MustParsePrefix("10.1.0.1/22")}})
	if len(a) != 1021 {
		t.Fatalf("/22: %d", len(a))
	}
}

// T-G2-06: a scan probes each target once, refuses a second start while it runs and stops.
func TestScanner(t *testing.T) {
	var mu sync.Mutex
	var got []netip.Addr
	gate := make(chan struct{})
	s := &Scanner{Now: func() int64 { return 7 },
		Probe: func(_ context.Context, a netip.Addr) error { mu.Lock(); got = append(got, a); mu.Unlock(); return nil },
		Pace: func(ctx context.Context) error {
			select {
			case <-gate:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}}
	ts := []netip.Addr{netip.MustParseAddr("192.168.7.2"), netip.MustParseAddr("192.168.7.3")}
	if err := s.Start(context.Background(), ts, []string{"192.168.7.0/29"}); err != nil {
		t.Fatal(err)
	}
	if s.Start(context.Background(), ts, nil) != ErrBusy {
		t.Fatal("second scan started")
	}
	gate <- struct{}{}
	s.Stop()
	st := s.Status()
	if st.State != ScanStopped || st.Probed != 1 || st.Started != 7 || len(got) != 1 {
		t.Fatalf("%+v %v", st, got)
	}
	close(gate)
	if err := s.Start(context.Background(), ts, nil); err != nil {
		t.Fatal(err)
	}
	s.Stop()
	if st := s.Status(); st.State != ScanDone && st.State != ScanStopped {
		t.Fatalf("%+v", st)
	}
}
