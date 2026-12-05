package dhcpc

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var stored = Lease{Addr: netip.MustParsePrefix("192.0.2.50/24"), Router: server, Server: server, Time: time.Hour,
	T1: 30 * time.Minute, T2: 52 * time.Minute}

func storeAt(t *testing.T, ends time.Time) FileStore {
	f := FileStore{Path: filepath.Join(t.TempDir(), "wan_lease.json"), Link: "wan0", MAC: mac}
	f.Save(stored, ends)
	return f
}

var t0 = time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)

// The file round-trips, is 0600, and is not taken for another link or MAC or when damaged.
func TestFileStore(t *testing.T) {
	f := storeAt(t, t0.Add(time.Hour))
	l, ends, ok := f.Load()
	if !ok || fmt.Sprint(l) != fmt.Sprint(stored) || !ends.Equal(t0.Add(time.Hour)) {
		t.Fatalf("%+v %v %v", l, ends, ok)
	}
	if fi, _ := os.Stat(f.Path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	other := f
	other.Link = "eth9"
	if _, _, ok := other.Load(); ok {
		t.Fatal("other link")
	}
	other = f
	other.MAC[5]++
	if _, _, ok := other.Load(); ok {
		t.Fatal("other mac")
	}
	if err := os.WriteFile(f.Path, []byte(`{"link":"wan0","mac":"02:00:00:00:00:07","addr":"192.0.2.50/0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := f.Load(); ok {
		t.Fatal("bad prefix taken")
	}
	f.Clear()
	if _, err := os.Stat(f.Path); !os.IsNotExist(err) {
		t.Fatal("not cleared")
	}
}

// INIT-REBOOT: a stored lease is asked for by broadcast REQUEST without DISCOVER; the ACK binds.
func TestRebootAck(t *testing.T) {
	f := storeAt(t, t0.Add(40*time.Minute))
	c, n, _, clk, stop := start(t, time.Hour, func(c *Client, _ *fakeNet) { c.Store = f })
	defer stop()
	until(t, clk, c, "bound", 1)
	if got := fmt.Sprint(n.take()); got != "[request 255.255.255.255]" {
		t.Fatalf("%v", got)
	}
	if _, ends, ok := f.Load(); !ok || !ends.After(t0.Add(59*time.Minute)) {
		t.Fatalf("not saved again: %v", ends)
	}
}

// Silence keeps the stored lease for the time it has left; a NAK clears it and starts INIT.
func TestRebootSilentAndNak(t *testing.T) {
	f := storeAt(t, t0.Add(40*time.Minute))
	c, _, h, clk, stop := start(t, time.Hour, func(c *Client, n *fakeNet) { c.Store, n.silent = f, true })
	until(t, clk, c, "bound", 1)
	stop()
	if h.bound[0] != "192.0.2.50/24 via 192.0.2.1 39m32s" { // 40 min less the 4+8+16 s of asking
		t.Fatalf("%v", h.bound)
	}
	if _, _, ok := f.Load(); !ok {
		t.Fatal("a stop must keep the lease")
	}
	c, n, _, clk, stop := start(t, time.Hour, func(c *Client, n *fakeNet) { c.Store, n.nak = f, true })
	defer stop()
	until(t, clk, c, "init", 0)
	if _, _, ok := f.Load(); ok {
		t.Fatal("NAK must clear the store")
	}
	if s := n.take(); len(s) == 0 || s[0] != "request 255.255.255.255" {
		t.Fatalf("%v", s)
	}
}

// An ended or future-dated stored lease is not used.
func TestRebootStale(t *testing.T) {
	for _, ends := range []time.Time{t0.Add(-time.Second), t0.Add(2 * time.Hour)} {
		f := storeAt(t, ends)
		c, n, _, clk, stop := start(t, time.Hour, func(c *Client, _ *fakeNet) { c.Store = f })
		until(t, clk, c, "bound", 1)
		stop()
		if got := fmt.Sprint(n.take()); got != "[discover 255.255.255.255 request 255.255.255.255]" {
			t.Fatalf("%v: %v", ends, got)
		}
	}
}

// An address in use is declined and not bound; a probe error does not block the lease.
func TestProbe(t *testing.T) {
	used := true
	c, n, h, clk, stop := start(t, time.Hour, func(c *Client, _ *fakeNet) {
		c.Probe = func(_ context.Context, a netip.Addr) (bool, error) {
			r := used
			used = false
			return r && a == given, nil
		}
	})
	defer stop()
	until(t, clk, c, "bound", 1)
	if got := fmt.Sprint(n.take()); got != "[discover 255.255.255.255 request 255.255.255.255 decline 255.255.255.255 discover 255.255.255.255 request 255.255.255.255]" {
		t.Fatalf("%v", got)
	}
	if len(h.bound) != 1 {
		t.Fatalf("%v", h.bound)
	}
	c2, _, _, clk2, stop2 := start(t, time.Hour, func(c *Client, _ *fakeNet) {
		c.Probe = func(context.Context, netip.Addr) (bool, error) { return true, fmt.Errorf("no socket") }
	})
	defer stop2()
	until(t, clk2, c2, "bound", 1)
}

// Only another host's ARP for the address is a conflict.
func TestConflict(t *testing.T) {
	addr := given.As4()
	msg := func(op byte, sha [6]byte, spa, tpa [4]byte) []byte {
		b := []byte{0, 1, 8, 0, 6, 4, 0, op}
		b = append(b, sha[:]...)
		b = append(b, spa[:]...)
		b = append(b, make([]byte, 6)...)
		return append(b, tpa[:]...)
	}
	other := [6]byte{2, 9, 9, 9, 9, 9}
	cases := map[string]bool{
		"reply":     conflict(msg(2, other, addr, [4]byte{}), mac, addr),
		"probe":     conflict(msg(1, other, [4]byte{}, addr), mac, addr),
		"own":       !conflict(msg(1, mac, [4]byte{}, addr), mac, addr),
		"elsewhere": !conflict(msg(1, other, [4]byte{192, 0, 2, 9}, [4]byte{192, 0, 2, 1}), mac, addr),
		"short":     !conflict(msg(2, other, addr, addr)[:27], mac, addr),
	}
	for name, ok := range cases {
		if !ok {
			t.Error(name)
		}
	}
}
