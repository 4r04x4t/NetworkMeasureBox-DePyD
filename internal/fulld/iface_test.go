//go:build !router

package fulld

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"nmb/internal/testbed/tier"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"nmb/internal/routerd"
	tclock "nmb/internal/testbed/clock"
	"nmb/internal/web/gui"
	"nmb/internal/web/login"
	"nmb/internal/web/server"
)

// Package S-02w (verify B2): the address table behind the web server's trust, the trusted list
// from nmb.conf, the health mapping and the server's Close.

func fakeClock() *tclock.FakeClock {
	return tclock.New(time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC), nil)
}

func ipNet(s string) *net.IPNet {
	p := netip.MustParsePrefix(s)
	return &net.IPNet{IP: p.Addr().AsSlice(), Mask: net.CIDRMask(p.Bits(), p.Addr().BitLen())}
}

// The table is read once and kept for ifaceRefresh on the clock; then read again.
func TestIfaceTableCachedAndRefreshed(t *testing.T) {
	clk := fakeClock()
	reads := 0
	name := "eth0"
	tbl := newIfaceTable(clk, func() (map[netip.Addr][]string, error) {
		reads++
		return map[netip.Addr][]string{netip.MustParseAddr("192.168.8.2"): {name}}, nil
	}, nil)
	lan := netip.MustParseAddr("192.168.8.2")
	for range 5 {
		if got, ok := tbl.Lookup(lan); !ok || got != "eth0" {
			t.Fatalf("lookup %q %v", got, ok)
		}
	}
	if reads != 1 {
		t.Fatalf("%d reads for five lookups within the refresh, want 1", reads)
	}
	name = "wlan0"
	clk.Advance(ifaceRefresh - time.Millisecond)
	if got, _ := tbl.Lookup(lan); got != "eth0" || reads != 1 {
		t.Fatalf("before the refresh: %q, %d reads", got, reads)
	}
	clk.Advance(time.Millisecond)
	if got, _ := tbl.Lookup(lan); got != "wlan0" || reads != 2 {
		t.Fatalf("at the refresh: %q, %d reads, want wlan0 and 2", got, reads)
	}
	if got, ok := tbl.Lookup(netip.MustParseAddr("::ffff:192.168.8.2")); !ok || got != "wlan0" {
		t.Fatalf("a mapped address: %q %v", got, ok)
	}
}

// An address on two interfaces names none (unknown: untrusted, listed or not); a table that
// cannot be read is empty (every address unknown).
func TestAddrTableRules(t *testing.T) {
	m, _ := addrTable(func() ([]linkAddrs, error) {
		return []linkAddrs{
			{name: "eth0", addrs: []net.Addr{ipNet("192.168.8.2/24"), ipNet("10.0.0.1/8")}},
			{name: "wg0", addrs: []net.Addr{ipNet("10.0.0.1/32"), &net.IPAddr{IP: net.IPv4(1, 2, 3, 4)}}},
		}, nil
	})
	tbl := newIfaceTable(fakeClock(), func() (map[netip.Addr][]string, error) { return m, nil }, nil)
	it := server.InterfaceTrust{Lookup: tbl.Lookup, Listed: []string{"eth0", "wg0"}}
	at := func(s string) netip.AddrPort { return netip.AddrPortFrom(netip.MustParseAddr(s), 8080) }
	if it.Trust(at("192.168.8.2")) != server.NetTrusted {
		t.Error("an address of a listed interface is not trusted")
	}
	if it.Trust(at("10.0.0.1")) == server.NetTrusted {
		t.Error("an address held by two interfaces is trusted")
	}
	if it.Trust(at("1.2.3.4")) == server.NetTrusted {
		t.Error("an address the table has no net for is trusted")
	}
	failed, err := addrTable(func() ([]linkAddrs, error) { return nil, syscall.EPERM })
	if failed != nil || err == nil {
		t.Fatalf("a failed read gives %v, %v; want nothing and the error", failed, err)
	}
	closed := server.InterfaceTrust{Lookup: newIfaceTable(fakeClock(), func() (map[netip.Addr][]string, error) { return failed, err }, nil).Lookup,
		Listed: []string{"eth0"}}
	if closed.Trust(at("192.168.8.2")) == server.NetTrusted || closed.Trust(at("127.0.0.1")) != server.NetTrusted {
		t.Error("without the table only the loopback is trusted")
	}
}

// [web] trusted_interfaces of the places' nmb.conf reaches the server's InterfaceTrust; a value
// that is refused reaches the daemon as its code.
func TestTrustedListReachesTheServer(t *testing.T) {
	p := tempPlaces(t)
	p.ConfFolder = filepath.Join(t.TempDir(), "etc")
	if err := os.Mkdir(p.ConfFolder, 0o755); err != nil { // #nosec G301 -- the settings folder's mode
		t.Fatal(err)
	}
	if err := os.Chmod(p.ConfFolder, 0o755); err != nil { // #nosec G302 -- the mode the code under test expects, whatever the umask (002 on the Pi)
		t.Fatal(err)
	}
	write := func(text string) {
		if err := os.WriteFile(filepath.Join(p.ConfFolder, "nmb.conf"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("[web]\nenabled = true\ntrusted_interfaces = eth0, tailscale0\n")
	d := p.Web(fakeClock())
	if d.TrustRefused != "" {
		t.Fatalf("a good list refused: %s", d.TrustRefused)
	}
	g := p.newGeneralWeb(nil)
	if got := g.trust(fakeClock(), nil).Listed; !slices.Equal(got, []string{"eth0", "tailscale0"}) {
		t.Fatalf("Listed %v", got)
	}
	write("[web]\ntrusted_interfaces = eth0 # the LAN\n")
	if d := p.Web(fakeClock()); d.TrustRefused != "inline_comment" {
		t.Fatalf("an inline comment: %q, want inline_comment", d.TrustRefused)
	}
	if got := p.newGeneralWeb(nil).trust(fakeClock(), nil).Listed; got != nil {
		t.Fatalf("Listed %v after a refusal", got)
	}
}

func TestHealthFromTheRecord(t *testing.T) {
	for state, want := range map[string]string{"ok": "ok", "degraded": "degraded", "starting": "starting",
		"stopping": "degraded", "failed": "failed", "": "failed", "OK": "failed"} {
		h := health(func() ([]byte, error) { return []byte(`{"state":"` + state + `"}`), nil })
		if got := h(); got != want {
			t.Errorf("state %q: %q, want %q", state, got, want)
		}
	}
	if h := health(func() ([]byte, error) { return nil, errors.New("x") }); h() != "failed" {
		t.Error("an unreadable record is not failed")
	}
}

// Close ends the status view's loop: its goroutine is gone when Close returns.
func TestCloseEndsTheViewLoop(t *testing.T) {
	if os.Getuid() == 0 {
		tier.NotRun(t, tier.TierUnit, "", tier.ReasonBoxScope, "run as root: the web server is never made as root")
	}
	u, err := gui.Load()
	if err != nil {
		t.Fatal(err)
	}
	p := tempPlaces(t)
	gl, ok := p.Web(fakeClock()).Login.(*login.General)
	if !ok {
		t.Fatal("the full build's login is not the general one")
	}
	g := p.newGeneralWeb(gl)
	srv, err := g.build(routerd.GeneralParts{Clock: fakeClock(), UI: u, Record: func() ([]byte, error) { return []byte(`{"state":"ok"}`), nil }})
	if err != nil {
		t.Fatal(err)
	}
	r := srv.(running)
	select {
	case <-r.done:
		t.Fatal("the view's loop ended before Close")
	default:
	}
	srv.Close()
	ctx, cancel := context.WithCancel(tier.RealDeadline(t, 5*time.Second))
	defer cancel()
	select {
	case <-r.done:
	case <-ctx.Done():
		t.Fatal("the view's loop still runs after Close")
	}
}

// A table that cannot be read (systemd's RestrictAddressFamilies without AF_NETLINK, or the
// filter: EPERM / EAFNOSUPPORT) is one warning line with its reason, not one per connection;
// after a read that worked, a new failure is said again.
func TestIfaceReadFailureSaidOnce(t *testing.T) {
	clk := fakeClock()
	var lines []string
	fail := error(syscall.EAFNOSUPPORT)
	g := &generalWeb{addrs: func() (map[netip.Addr][]string, error) {
		if fail != nil {
			return nil, fail
		}
		return map[netip.Addr][]string{netip.MustParseAddr("192.168.8.2"): {"eth0"}}, nil
	}, trusted: []string{"eth0"}}
	it := g.trust(clk, func(event, _, reason string) { lines = append(lines, event+" "+reason) })
	lan := netip.AddrPortFrom(netip.MustParseAddr("192.168.8.2"), 8080)
	for range 3 {
		if it.Trust(lan) == server.NetTrusted {
			t.Fatal("trusted without the table")
		}
		clk.Advance(ifaceRefresh)
	}
	if !slices.Equal(lines, []string{EventIfaceReadFailed + " family_not_supported"}) {
		t.Fatalf("lines %v, want one", lines)
	}
	fail = nil
	if it.Trust(lan) != server.NetTrusted {
		t.Fatal("not trusted once the table reads")
	}
	clk.Advance(ifaceRefresh)
	fail = errors.New("x")
	if it.Trust(lan); !slices.Equal(lines[1:], []string{EventIfaceReadFailed + " read_failed"}) {
		t.Fatalf("lines %v after a new failure", lines)
	}
	if readReason(syscall.EPERM) != "not_permitted" {
		t.Fatal("EPERM")
	}
}
