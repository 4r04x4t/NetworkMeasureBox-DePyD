//go:build !router

package netdsvc

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"nmb/internal/landev"
	"nmb/internal/netd/dhcpd"
	"nmb/internal/testbed/clock"
	"nmb/platform/linux/rtnl"
)

type fakeNeigh struct {
	links []rtnl.Link
	addrs []rtnl.Addr
	ns    []rtnl.Neigh
}

func (f fakeNeigh) Links(context.Context) ([]rtnl.Link, error)        { return f.links, nil }
func (f fakeNeigh) Addrs(context.Context, uint8) ([]rtnl.Addr, error) { return f.addrs, nil }
func (f fakeNeigh) Neighbours(context.Context, uint8) ([]rtnl.Neigh, error) {
	return f.ns, nil
}

func lanFixture(t *testing.T, lanFile string) (*LANDevices, *[]netip.Addr) {
	t.Helper()
	k := fakeNeigh{
		links: []rtnl.Link{{Index: 2, Name: "lan0"}, {Index: 3, Name: "wan0"}},
		addrs: []rtnl.Addr{{Link: 2, Prefix: netip.MustParsePrefix("192.168.50.1/29")}, {Link: 3, Prefix: netip.MustParsePrefix("10.9.0.5/24")}},
		ns: []rtnl.Neigh{
			{Link: 2, IP: netip.MustParseAddr("192.168.50.2"), MAC: [6]byte{0xb8, 0x27, 0xeb, 0, 0, 2}, HasLL: true, State: rtnl.NudReachable},
			{Link: 3, IP: netip.MustParseAddr("10.9.0.1"), MAC: [6]byte{0xb8, 0x27, 0xeb, 0, 0, 1}, HasLL: true, State: rtnl.NudReachable},
		},
	}
	var mu sync.Mutex
	var probed []netip.Addr
	st := func() Status {
		return Status{Measuring: Measuring{Link: "wan0"}, DHCP: &dhcpd.Status{List: []dhcpd.LeaseView{{IP: "192.168.50.2", Host: "printer"}}}}
	}
	l := &LANDevices{K: k, Status: st, LANFile: lanFile, OUI: landev.NewOUI(nil), Scanner: &landev.Scanner{
		Now:  func() int64 { return 1 },
		Pace: func(ctx context.Context) error { return ctx.Err() },
		Probe: func(_ context.Context, a netip.Addr) error {
			mu.Lock()
			probed = append(probed, a)
			mu.Unlock()
			return nil
		}}}
	return l, &probed
}

// T-G2-07: in router mode the list and the scan cover the published LAN segment only, never the
// uplink; the lease name joins by address.
func TestLANDevicesRouterScope(t *testing.T) {
	f := filepath.Join(t.TempDir(), "lan.json")
	if err := os.WriteFile(f, []byte(`{"link":"lan0","addr":"192.168.50.1/29"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	l, probed := lanFixture(t, f)
	got := l.Call(context.Background(), OpLANDevices)
	if got.State != landev.StateOK || len(got.Devices) != 1 || got.Devices[0].Name != "printer" || got.Devices[0].Link != "lan0" {
		t.Fatalf("%+v", got)
	}
	l.Call(context.Background(), OpLANScan)
	for l.Scanner.Status().State == landev.ScanRunning {
		runtime.Gosched()
	}
	for _, a := range *probed {
		if !netip.MustParsePrefix("192.168.50.0/29").Contains(a) || a == netip.MustParseAddr("192.168.50.1") {
			t.Fatalf("probed %v outside the LAN", a)
		}
	}
	if len(*probed) != 5 {
		t.Fatalf("probed %v", *probed)
	}
}

// T-G2-08: without router mode the LAN is the measuring link.
func TestLANDevicesMeasuringScope(t *testing.T) {
	l, _ := lanFixture(t, filepath.Join(t.TempDir(), "none.json"))
	got := l.Call(context.Background(), OpLANDevices)
	if len(got.Devices) != 1 || got.Devices[0].IP != "10.9.0.1" {
		t.Fatalf("%+v", got)
	}
}

// T-G2-09: an unknown lan verb is refused.
func TestLANVerbRefused(t *testing.T) {
	s := &Server{Clock: clock.New(time.Unix(1700000000, 0), time.UTC), LAN: func(context.Context, string) landev.List { return landev.List{State: "ok"} }}
	if string(s.lanVerb([]byte(`{"op":"lan.flood"}`))) != `{"refused":"bad_request"}` {
		t.Fatal("unknown verb accepted")
	}
	if string((&Server{}).lanVerb([]byte(`{"op":"lan.devices"}`))) != `{"refused":"bad_request"}` {
		t.Fatal("verb without LAN accepted")
	}
}
