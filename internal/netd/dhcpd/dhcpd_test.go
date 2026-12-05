package dhcpd

import (
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

var (
	macA = [6]byte{2, 0, 0, 0, 0, 0xa}
	macB = [6]byte{2, 0, 0, 0, 0, 0xb}
	own  = [6]byte{2, 0, 0, 0, 0, 1}
	t0   = time.Date(2023, 11, 14, 22, 13, 20, 0, time.UTC) // Unix 1700000000
)

func plan() Plan {
	return Plan{Addr: netip.MustParsePrefix("198.51.100.1/24"), Start: netip.MustParseAddr("198.51.100.10"),
		End: netip.MustParseAddr("198.51.100.12"), Lease: time.Hour, DNS: []netip.Addr{netip.MustParseAddr("198.51.100.1")}}
}

func handler(now *time.Time) *Handler {
	p := plan()
	return &Handler{Plan: p, Own: own, Pool: &Pool{Start: p.Start, End: p.End, Self: p.Addr.Addr(), Lease: p.Lease, Now: func() time.Time { return *now }}}
}

// request builds a client message the way a client does (op 1).
func request(typ byte, mac [6]byte, opts func(*Msg)) Msg {
	m := Msg{Op: 1, Type: typ, XID: 7, CHAddr: mac}
	if opts != nil {
		opts(&m)
	}
	b := discover(m.XID, mac)
	b[0] = 1
	if m.CIAddr.IsValid() {
		put4(b[12:16], m.CIAddr)
	}
	o := []byte{53, 1, typ}
	if m.ReqIP.IsValid() {
		o = opt4(o, 50, m.ReqIP)
	}
	if m.ServerID.IsValid() {
		o = opt4(o, 54, m.ServerID)
	}
	b = append(append(b[:240], o...), 255)
	got, err := Parse(b)
	if err != nil {
		panic(err)
	}
	return got
}

func answer(t *testing.T, h *Handler, m Msg) (Msg, netip.AddrPort) {
	t.Helper()
	b, to, ok := h.Handle(m)
	if !ok {
		t.Fatalf("no answer to %d", m.Type)
	}
	r, err := Parse(b)
	if err != nil || r.Op != 2 || r.XID != m.XID || r.CHAddr != m.CHAddr || len(b) < minReply {
		t.Fatalf("reply %+v %v", r, err)
	}
	return r, to
}

// DORA, a renewal by unicast, an authoritative NAK, the pool's end, release and decline.
func TestHandler(t *testing.T) {
	now := t0
	h := handler(&now)
	self := plan().Addr.Addr()
	off, to := answer(t, h, request(Discover, macA, nil))
	if off.Type != Offer || off.YIAddr.String() != "198.51.100.10" || off.ServerID != self || to != broadcast4 {
		t.Fatalf("offer %+v to %v", off, to)
	}
	ack, _ := answer(t, h, request(Request, macA, func(m *Msg) { m.ReqIP, m.ServerID = off.YIAddr, self }))
	if ack.Type != Ack || ack.YIAddr != off.YIAddr {
		t.Fatalf("ack %+v", ack)
	}
	ren, to := answer(t, h, request(Request, macA, func(m *Msg) { m.CIAddr = off.YIAddr }))
	if ren.Type != Ack || to != netip.AddrPortFrom(off.YIAddr, 68) {
		t.Fatalf("renew %+v to %v", ren, to)
	}
	nak, to := answer(t, h, request(Request, macB, func(m *Msg) { m.ReqIP = off.YIAddr }))
	if nak.Type != Nak || to != broadcast4 {
		t.Fatalf("taken address: %+v", nak)
	}
	if r, _ := answer(t, h, request(Request, macB, func(m *Msg) { m.ReqIP = netip.MustParseAddr("192.0.2.5") })); r.Type != Nak {
		t.Fatal("an address of another network was not refused")
	}
	if _, _, ok := h.Handle(request(Discover, own, nil)); ok {
		t.Fatal("the box's own probe was answered")
	}
	h.Handle(request(Release, macA, func(m *Msg) { m.CIAddr, m.ServerID = off.YIAddr, self }))
	if len(h.Pool.Leases()) != 0 {
		t.Fatal("release kept the lease")
	}
}

func TestPoolFullAndDecline(t *testing.T) {
	now := t0
	h := handler(&now)
	for i, mac := range [][6]byte{{2, 1}, {2, 2}, {2, 3}} {
		a, ok := h.Pool.Offer(mac, netip.Addr{})
		if !ok || !h.Pool.Commit(mac, a, "") {
			t.Fatalf("client %d: %v", i, a)
		}
	}
	if _, ok := h.Pool.Offer([6]byte{2, 4}, netip.Addr{}); ok {
		t.Fatal("offer from a full pool")
	}
	now = now.Add(2 * time.Hour) // every lease expired
	a, ok := h.Pool.Offer([6]byte{2, 4}, netip.Addr{})
	if !ok || !h.Pool.Commit([6]byte{2, 4}, a, "") {
		t.Fatal("expired leases not reused")
	}
	h.Pool.Decline([6]byte{2, 4}, a)
	if b, _ := h.Pool.Offer([6]byte{2, 5}, a); b == a {
		t.Fatal("a declined address offered again at once")
	}
}

func TestLeaseFile(t *testing.T) {
	f := &LeaseFile{Path: filepath.Join(t.TempDir(), "leases.json")}
	in := []Lease{{MAC: macA, IP: netip.MustParseAddr("198.51.100.10"), Expires: t0.Add(time.Hour), Host: "pc-1"}, {MAC: macB, IP: netip.MustParseAddr("198.51.100.11")}}
	f.Save(in)
	got := f.Load()
	if len(got) != 2 || got[0].IP != in[0].IP || !got[0].Expires.Equal(in[0].Expires) || !got[1].Expires.IsZero() || got[0].Host != "pc-1" {
		t.Fatalf("%+v", got)
	}
	now := t0
	p := &Pool{Start: plan().Start, End: plan().End, Self: plan().Addr.Addr(), Now: func() time.Time { return now }}
	p.Restore(append(got, Lease{MAC: [6]byte{2, 9}, IP: netip.MustParseAddr("192.0.2.1")}))
	if len(p.Leases()) != 2 {
		t.Fatalf("restore: %+v", p.Leases())
	}
}

func FuzzParse(f *testing.F) {
	f.Add(discover(1, macA))
	f.Fuzz(func(t *testing.T, b []byte) {
		now := t0
		if m, err := Parse(b); err == nil {
			handler(&now).Handle(m)
		}
	})
}

func TestDNSFrom(t *testing.T) {
	files := map[string]string{
		ResolverFiles[0]: "# x\nnameserver 192.0.2.53\nnameserver ::1\nnameserver 127.0.0.1\nnameserver 192.0.2.54\n",
		ResolverFiles[1]: "nameserver 127.0.0.53\n",
	}
	got := DNSFrom(func(p string) []byte { return []byte(files[p]) })
	if len(got) != 2 || got[0].String() != "192.0.2.53" {
		t.Fatalf("%v", got)
	}
	delete(files, ResolverFiles[0])
	if got := DNSFrom(func(p string) []byte { return []byte(files[p]) }); got != nil {
		t.Fatalf("stub only: %v", got)
	}
}

// The owner's lease list: host name from option 12 (a hostile one dropped), MAC masked to its
// last two bytes, sorted by address, bounded by MaxListed.
func TestLeaseViews(t *testing.T) {
	m := request(Request, macA, func(m *Msg) { m.ReqIP = netip.MustParseAddr("198.51.100.11") })
	b := raw(m)
	b = append(b[:len(b)-1], 12, 6, 'l', 'a', 'p', 't', 'o', 'p', 255)
	got, err := Parse(b)
	if err != nil || got.Hostname != "laptop" {
		t.Fatalf("%+v %v", got, err)
	}
	if cleanHost([]byte("<b>x</b>")) != "" || cleanHost([]byte("a b")) != "" {
		t.Fatal("a hostile host name was kept")
	}
	now := t0
	h := handler(&now)
	answer(t, h, got)
	h.Pool.Commit(macB, netip.MustParseAddr("198.51.100.10"), "")
	v, cut := views(h.Pool.Leases())
	if cut || len(v) != 2 || v[0].IP != "198.51.100.10" || v[1].Host != "laptop" || v[1].MAC != "**:**:**:**:00:0a" || v[1].Expires != t0.Add(time.Hour).Unix() {
		t.Fatalf("%+v", v)
	}
	many := make([]Lease, MaxListed+1)
	for i := range many {
		many[i] = Lease{IP: netip.AddrFrom4([4]byte{10, 0, byte(i >> 8), byte(i)})}
	}
	if v, cut := views(many); !cut || len(v) != MaxListed {
		t.Fatal("the list is not bounded")
	}
}

// The Wi-Fi share may sit inside its own range (Python's behaviour): the pool never offers the
// box's address, neither in its scan nor when a client asks for it.
func TestPoolSkipsSelfInsideRange(t *testing.T) {
	now := t0
	self := netip.MustParseAddr("198.51.100.11")
	p := &Pool{Start: netip.MustParseAddr("198.51.100.10"), End: netip.MustParseAddr("198.51.100.12"), Self: self,
		Now: func() time.Time { return now }}
	if a, ok := p.Offer(macA, self); !ok || a == self {
		t.Fatalf("asked for the box's address: %v %v", a, ok)
	}
	if !p.Commit(macA, netip.MustParseAddr("198.51.100.10"), "") {
		t.Fatal("commit")
	}
	if a, ok := p.Offer(macB, netip.Addr{}); !ok || a != netip.MustParseAddr("198.51.100.12") {
		t.Fatalf("second client: %v %v, want .12 (.11 is the box)", a, ok)
	}
	if p.Commit(macB, self, "") {
		t.Fatal("committed the box's own address")
	}
}
