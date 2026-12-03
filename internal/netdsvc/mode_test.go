//go:build !router

package netdsvc

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
	"nmb/internal/netd/dhcpd"
	"nmb/internal/netd/firewall"
	"nmb/internal/netd/lan"
	"nmb/internal/testbed/clock"
	"nmb/netd/link"
	"nmb/netd/mode"
	"nmb/platform/linux/nft"
	"nmb/platform/linux/rtnl"
	"nmb/platform/linux/sockdiag"
)

type fwBackend struct{ tables map[string]bool }

func (b *fwBackend) Apply(_ context.Context, ts []nft.Table) error {
	for _, t := range ts {
		b.tables[t.Name] = true
	}
	return nil
}
func (b *fwBackend) Verify(context.Context, nft.Table) (string, error) { return "", nil }
func (b *fwBackend) Remove(_ context.Context, names []string) error {
	for _, n := range names {
		delete(b.tables, n)
	}
	return nil
}

type fwd struct{ on bool }

// fakeNet records the LAN address writes and keeps them in the fake kernel's snapshot.
type fakeNet struct {
	k   *fakeKernel
	ops []string
}

func (f *fakeNet) Checkpoint(context.Context) (rtnl.Checkpoint, error) { return rtnl.Checkpoint{}, nil }
func (f *fakeNet) Rollback(context.Context, rtnl.Checkpoint) error     { return nil }
func (f *fakeNet) AddrAdd(_ context.Context, idx int32, p netip.Prefix) error {
	f.ops = append(f.ops, "add "+p.String())
	f.k.mu.Lock()
	defer f.k.mu.Unlock()
	next := *f.k.snap
	next.Addrs = append(slices.Clone(next.Addrs), rtnl.Addr{Link: idx, Prefix: p, Proto: rtnl.ProtoNMB})
	f.k.snap = &next
	return nil
}
func (f *fakeNet) AddrDel(_ context.Context, idx int32, p netip.Prefix) error {
	f.ops = append(f.ops, "del "+p.String())
	f.k.mu.Lock()
	defer f.k.mu.Unlock()
	next := *f.k.snap
	next.Addrs = slices.DeleteFunc(slices.Clone(next.Addrs), func(a rtnl.Addr) bool { return a.Link == idx && a.Prefix == p })
	f.k.snap = &next
	return nil
}

func (f *fwd) Set(_ string, on bool) error { f.on = on; return nil }

type bed struct {
	ctl  *ModeCtl
	be   *fwBackend
	fwd  *fwd
	clk  *clock.FakeClock
	dir  string
	kern *fakeKernel
	net  *fakeNet
	dhcp *fakeDHCP
}

type fakeDHCP struct {
	link    string
	plan    dhcpd.Plan
	running chan struct{}
	stopped bool
}

func (f *fakeDHCP) Run(ctx context.Context) {
	close(f.running)
	<-ctx.Done()
	f.stopped = true
}
func (f *fakeDHCP) Status() dhcpd.Status { return dhcpd.Status{State: dhcpd.StateServing} }

func newBed(t *testing.T, dir string) *bed {
	t.Helper()
	b := &bed{be: &fwBackend{tables: map[string]bool{}}, fwd: &fwd{}, clk: clock.New(time.Unix(1700000000, 0), time.UTC), dir: dir,
		kern: &fakeKernel{snap: snapshot()}}
	fw := &firewall.Controller{Backend: b.be, Forward: b.fwd, Enforce: func() (bool, string) { return false, "off" },
		Conns: func(context.Context, []uint16) ([]sockdiag.Conn, error) {
			return []sockdiag.Conn{{Local: netip.MustParseAddrPort("192.0.2.10:22")}}, nil
		}}
	b.net = &fakeNet{k: b.kern}
	b.ctl = NewModeCtl(fw, b.kern, b.net, mode.FileStore{Path: filepath.Join(dir, "pending.json")}, filepath.Join(dir, "mode.json"),
		func() int64 { return 1700000000 }, nil).WithLAN(func() (lan.Config, error) {
		return lan.Config{Addr: netip.MustParsePrefix("198.51.100.1/26"), DHCP: true,
			Start: netip.MustParseAddr("198.51.100.10"), End: netip.MustParseAddr("198.51.100.20")}, nil
	}).WithDHCP(func(link string, mac [6]byte, p dhcpd.Plan) DHCPServer {
		b.dhcp = &fakeDHCP{link: link, plan: p, running: make(chan struct{})}
		return b.dhcp
	}, nil).WithLANFile(filepath.Join(dir, "lan.json"))
	b.ctl.start(context.Background())
	return b
}

func (b *bed) call(r ModeRequest) ModeReply {
	return b.ctl.do(context.Background(), r, b.clk.Mono())
}

func routerReq(id string) ModeRequest {
	return ModeRequest{Op: OpModeSet, Mode: link.ModeRouter, LAN: "eth0", WAN: "eth1", ChangeID: id, DeadlineS: 60}
}

// The owner's switch to router mode: NAT and forwarding on, reverted when not confirmed.
func TestModeRouterReverts(t *testing.T) {
	b := newBed(t, t.TempDir())
	if b.ctl.sw.Active() != link.ModeStandalone || b.fwd.on {
		t.Fatal("start is not standalone")
	}
	if a := b.call(routerReq("c1")); !a.Applied || a.ConfirmBy != 1700000060 {
		t.Fatalf("set: %+v", a)
	}
	if !b.be.tables[firewall.TableNAT] || !b.fwd.on || strings.Join(b.net.ops, ",") != "add 198.51.100.1/26" {
		t.Fatalf("router not built: %v fwd %v addr %v", b.be.tables, b.fwd.on, b.net.ops)
	}
	checkDHCPStarted(t, b)
	checkPublished(t, b, true)
	b.clk.Advance(61 * time.Second)
	b.ctl.tick(context.Background(), b.clk.Mono())
	if !b.dhcp.stopped || b.ctl.ap.dhcpStatus() != nil {
		t.Fatal("DHCP kept serving after the revert")
	}
	checkPublished(t, b, false)
	if b.ctl.sw.Active() != link.ModeStandalone || b.fwd.on || b.be.tables[firewall.TableNAT] || len(b.net.ops) != 2 || b.net.ops[1] != "del 198.51.100.1/26" {
		t.Fatalf("not reverted: %s fwd %v tables %v addr %v", b.ctl.sw.Active(), b.fwd.on, b.be.tables, b.net.ops)
	}
}

// Confirmed router mode is kept across a restart; a change pending at the restart is undone.
func TestModeConfirmAndRestart(t *testing.T) {
	dir := t.TempDir()
	b := newBed(t, dir)
	b.call(routerReq("c1"))
	if a := b.call(ModeRequest{Op: OpModeConfirm, ChangeID: "c1"}); !a.Applied {
		t.Fatalf("confirm: %+v", a)
	}
	b.ctl.save()
	again := newBed(t, dir)
	if again.ctl.sw.Active() != link.ModeRouter || !again.fwd.on {
		t.Fatalf("restart lost router mode: %s", again.ctl.sw.Active())
	}
	again.call(ModeRequest{Op: OpModeSet, Mode: link.ModeStandalone, ChangeID: "c2"})
	again.ctl.save()
	third := newBed(t, dir) // c2 was never confirmed: back to router
	if third.ctl.sw.Active() != link.ModeRouter {
		t.Fatalf("pending change survived a restart: %s", third.ctl.sw.Active())
	}
}

// Refusals change nothing: a missing link, bridge mode (not built yet), bad arguments.
func TestModeRefusals(t *testing.T) {
	b := newBed(t, t.TempDir())
	for _, r := range []ModeRequest{
		{Op: OpModeSet, Mode: link.ModeRouter, LAN: "eth0", WAN: "eth9", ChangeID: "a"},
		{Op: OpModeSet, Mode: link.ModeBridge, ChangeID: "b"},
		{Op: OpModeSet, Mode: link.ModeRouter, LAN: "eth0", WAN: "eth0", ChangeID: "c"},
		{Op: OpModeSet, Mode: link.ModeStandalone, LAN: "eth0", ChangeID: "d"},
		{Op: OpModeConfirm, ChangeID: "nothing"},
	} {
		if a := b.call(r); a.Applied || a.Code == "" {
			t.Errorf("%+v: %+v", r, a)
		}
	}
	if b.ctl.sw.Active() != link.ModeStandalone || b.fwd.on || b.be.tables[firewall.TableNAT] {
		t.Fatal("a refusal changed the mode")
	}
	if _, err := os.Stat(filepath.Join(b.dir, "pending.json")); err == nil {
		t.Fatal("a refused change left a pending record")
	}
}

// The socket's mode verbs: strict JSON, answered by the loop's Call.
func TestServerMode(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	me := uint32(os.Getuid()) // #nosec G115 -- a uid fits
	var got ModeRequest
	dial := serveMode(t, ctx, []uint32{me}, func(_ context.Context, r ModeRequest) ModeReply {
		got = r
		return ModeReply{Applied: true, ConfirmBy: 5}
	})
	clk := nmbclock.New(nil, nil)
	a, err := CallMode(ctx, dial, clk, routerReq("x1"))
	if err != nil || !a.Applied || got.WAN != "eth1" {
		t.Fatalf("%+v %v %+v", a, err, got)
	}
	c, err := dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c.Write([]byte(`{"op":"mode.set","mode":"router","extra":1}` + "\n"))
	buf := make([]byte, 128)
	n, _ := c.Read(buf)
	_ = c.Close()
	if string(buf[:n]) != `{"refused":"bad_request"}`+"\n" {
		t.Fatalf("extra member: %q", buf[:n])
	}
}

func checkDHCPStarted(t *testing.T, b *bed) {
	t.Helper()
	if b.dhcp == nil || b.dhcp.link != "eth0" || b.dhcp.plan.Addr.String() != "198.51.100.1/26" {
		t.Fatalf("DHCP not started: %+v", b.dhcp)
	}
	<-b.dhcp.running
}

// N-12: router mode publishes its LAN for the forwarder (readable by others) and DHCP hands out
// the box's LAN address as DNS; leaving router mode removes the file.
func checkPublished(t *testing.T, b *bed, want bool) {
	t.Helper()
	p := filepath.Join(b.dir, "lan.json")
	raw, err := os.ReadFile(p) // #nosec G304 -- the test's own folder
	if !want {
		if err == nil {
			t.Fatalf("lan.json left: %s", raw)
		}
		return
	}
	fi, serr := os.Stat(p)
	if err != nil || serr != nil || string(raw) != `{"link":"eth0","addr":"198.51.100.1/26"}` || fi.Mode().Perm() != 0o644 {
		t.Fatalf("lan.json %q %v", raw, err)
	}
	if d := b.dhcp.plan.DNS; len(d) != 1 || d[0].String() != "198.51.100.1" {
		t.Fatalf("DHCP DNS %v", d)
	}
}
