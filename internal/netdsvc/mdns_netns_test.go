//go:build !router

package netdsvc

import (
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	nmbclock "nmb/internal/clock"
	"nmb/internal/landev"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
	"nmb/platform/linux/rtnl"
)

// G2b and OPENS-1 item 4 on a real kernel: the box's served LAN link (l0) lists a host it has
// talked to as a neighbour, with the .local name the host announced for its own address; a name
// the host announces for another address is not taken; the box sends nothing to 5353.
func TestLANDevicesMDNSInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		box, host := b.Node("box"), b.Node("host")
		b.Cable(box, "l0", host, "h0")
		b.Addr(box, "l0", netip.PrefixFrom(wan(1), 24))
		b.Addr(host, "h0", netip.PrefixFrom(wan(9), 24))
		ctx, stop := context.WithCancel(tier.RealDeadline(t, 30*time.Second))
		defer stop()
		clk := nmbclock.New(nil, nil)
		var be *rtnl.Backend
		if err := box.Do(func() (err error) { be, err = rtnl.Open(); return err }); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = be.Close() }()
		lanFile := filepath.Join(t.TempDir(), "lan.json")
		if err := os.WriteFile(lanFile, []byte(`{"link":"l0"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		l := &LANDevices{K: be, Status: func() Status { return Status{} }, LANFile: lanFile, OUI: landev.NewOUI(nil),
			Scanner: &landev.Scanner{}, MDNS: &landev.MDNSCache{}, Now: clk.Mono}
		hc := hostSocket(t, host)
		defer func() { _ = hc.Close() }()
		m := &MDNS{Links: l.ServedLinks, Cache: l.MDNS, Clock: clk,
			Open: func(link string) (c net.PacketConn, err error) {
				err = box.Do(func() (e error) { c, e = listenMDNS(link); return e })
				return c, err
			}}
		go m.Run(ctx)
		_ = box.Do(func() error { return landev.UDPProbe(ctx, wan(9)) }) // the box talks to the host: a neighbour
		for l.MDNS.Names(clk.Mono())[wan(9)] == "" {
			announce(t, hc, "printer.local", wan(9))
			announce(t, hc, "fake.local", wan(77)) // for another address: refused
			if ctx.Err() != nil {
				t.Fatal("the announcement was not heard")
			}
			time.Sleep(200 * time.Millisecond)
		}
		list := l.Call(ctx, OpLANDevices)
		if len(list.Devices) != 1 || list.Devices[0].Name != "printer" || list.Devices[0].Source != "mdns" {
			t.Fatalf("list %+v", list)
		}
		if n := l.MDNS.Names(clk.Mono()); len(n) != 1 {
			t.Fatalf("a name for another address was taken: %v", n)
		}
		quietFromBox(t, hc, wan(1))
	})
}

// hostSocket is the host's mDNS socket on h0: it sends announcements and hears the group.
func hostSocket(t *testing.T, host *netns.Node) *net.UDPConn {
	t.Helper()
	var c net.PacketConn
	err := host.Do(func() (e error) {
		ifi, e := net.InterfaceByName("h0")
		if e != nil {
			return e
		}
		lc := net.ListenConfig{Control: groupControl(ifi.Index)}
		c, e = lc.ListenPacket(context.Background(), "udp4", "0.0.0.0:5353")
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	return c.(*net.UDPConn)
}

// groupControl sets the sending link and joins the group on it.
func groupControl(index int) func(_, _ string, rc syscall.RawConn) error {
	mr := &unix.IPMreqn{Multiaddr: mdnsGroup, Ifindex: int32(index)} // #nosec G115 -- an ifindex
	return func(_, _ string, rc syscall.RawConn) error {
		var serr error
		if err := rc.Control(func(fd uintptr) { serr = joinOn(int(fd), mr) }); err != nil {
			return err
		}
		return serr
	}
}

func joinOn(fd int, mr *unix.IPMreqn) error {
	if err := unix.SetsockoptIPMreqn(fd, unix.IPPROTO_IP, unix.IP_MULTICAST_IF, mr); err != nil {
		return err
	}
	return unix.SetsockoptIPMreqn(fd, unix.IPPROTO_IP, unix.IP_ADD_MEMBERSHIP, mr)
}

// announce sends an mDNS response with one A record of name for addr.
func announce(t *testing.T, c *net.UDPConn, name string, addr netip.Addr) {
	t.Helper()
	b := []byte{0, 0, 0x84, 0, 0, 0, 0, 1, 0, 0, 0, 0}
	for _, label := range []string{name[:len(name)-len(".local")], "local"} {
		b = append(append(b, byte(len(label))), label...) // #nosec G115 -- small test values; a Linux uid fits uint32
	}
	b = append(b, 0, 0, 1, 0x80, 1)
	b = binary.BigEndian.AppendUint32(b, 120)
	a4 := addr.As4()
	b = append(append(b, 0, 4), a4[:]...)
	if _, err := c.WriteToUDPAddrPort(b, netip.AddrPortFrom(netip.AddrFrom4(mdnsGroup), mdnsPort)); err != nil {
		t.Fatal(err)
	}
}

// quietFromBox: in one second the host hears nothing from the box's address on 5353.
func quietFromBox(t *testing.T, c *net.UDPConn, box netip.Addr) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 1500)
	for {
		_, from, err := c.ReadFromUDPAddrPort(buf)
		if err != nil {
			return
		}
		if from.Addr().Unmap() == box {
			t.Fatalf("the box sent to the mDNS group from %v", from)
		}
	}
}
