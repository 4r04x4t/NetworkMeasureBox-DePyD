//go:build !router

package fulld

import (
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/runner"
	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
)

// payload is what the test sends through the chosen uplink.
const payload = 256 << 10

// G5c on a real kernel namespace: box a has v0 to isp1 (the best default route, metric 100) and
// w0 to isp2 (metric 200); both ISPs serve the same address. With measurement_interface = w0
// the chooser picks w0 from a fresh read of the kernel, and the pinned dialer's bytes cross the
// w0 cable and reach isp2's server, while the default route would have taken v0.
func TestUplinkPinnedInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		a, isp1, isp2 := b.Node("a"), b.Node("isp1"), b.Node("isp2")
		cv := b.Cable(a, "v0", isp1, "i0")
		cw := b.Cable(a, "w0", isp2, "j0")
		gw1, gw2 := reserved.IPv4(reserved.BlockBoxWAN, 1), reserved.IPv4(reserved.BlockISP, 1)
		target := reserved.IPv4(reserved.BlockInternet, 9)
		b.Addr(isp1, "i0", netip.PrefixFrom(gw1, 24))
		b.Addr(isp2, "j0", netip.PrefixFrom(gw2, 24))
		b.Addr(isp1, "lo", netip.PrefixFrom(target, 32))
		b.Addr(isp2, "lo", netip.PrefixFrom(target, 32))
		src := reserved.IPv4(reserved.BlockISP, 2)
		b.Addr(a, "v0", netip.PrefixFrom(reserved.IPv4(reserved.BlockBoxWAN, 2), 24))
		b.Addr(a, "w0", netip.PrefixFrom(src, 24))
		def := netip.MustParsePrefix("0.0.0.0/0")
		b.RouteMetric(a, def, gw1, 100)
		b.RouteMetric(a, def, gw2, 200)
		b.Route(isp1, def, reserved.IPv4(reserved.BlockBoxWAN, 2))
		b.Route(isp2, def, src)
		got1, got2 := serve(t, isp1, target), serve(t, isp2, target)

		conf := uplinkConf{src: confWith(t, "[network]\nmeasurement_interface = w0\n"), keys: schema.Load(), snap: readSnapshot}
		var up runner.Uplink
		var err error
		if derr := a.Do(func() error { up, err = conf.choose(); return nil }); derr != nil || err != nil {
			t.Fatalf("choose: %v %v", derr, err)
		}
		if up.Link != "w0" || up.Src4 != src {
			t.Fatalf("uplink %+v", up)
		}
		w := b.Watch(cv, cw)
		if derr := a.Do(func() error { err = send(t, pinDial(up.Link), target); return nil }); derr != nil || err != nil {
			t.Fatalf("send: %v %v", derr, err)
		}
		select {
		case n := <-got2:
			if n != payload {
				t.Fatalf("isp2 got %d bytes, want %d", n, payload)
			}
		case n := <-got1:
			t.Fatalf("isp1 (the default route) got %d bytes, isp2 nothing", n)
		case <-tier.RealDeadline(t, 20*time.Second).Done():
			t.Fatal("no server got the bytes")
		}
		netns.AssertTrafficOn(t, w, cw, payload)
		if tr := w.Traffic(cv); tr.Bytes() > payload/16 {
			t.Fatalf("v0 carried %d bytes", tr.Bytes())
		}
	})
}

// confWith is a settings folder with root's nmb.conf of text.
func confWith(t *testing.T, text string) speedconf.Source {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, speedconf.FileName), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return speedconf.Source{Folder: dir, Owner: uint32(os.Getuid())} // #nosec G115 -- a uid
}

// serve runs a TCP server on target:5201 in the node; the channel gets the bytes of one client.
func serve(t *testing.T, n *netns.Node, target netip.Addr) <-chan int64 {
	t.Helper()
	var ln net.Listener
	if err := n.Do(func() (err error) {
		ln, err = net.Listen("tcp4", netip.AddrPortFrom(target, 5201).String())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	out := make(chan int64, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		_ = c.SetDeadline(time.Now().Add(20 * time.Second))
		k, _ := io.Copy(io.Discard, c)
		out <- k
	}()
	return out
}

// send connects with dial and writes payload bytes.
func send(t *testing.T, dial speed.DialFunc, target netip.Addr) error {
	ctx := tier.RealDeadline(t, 20*time.Second)
	c, err := dial(ctx, "tcp4", netip.AddrPortFrom(target, 5201).String())
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	_, err = c.Write(make([]byte, payload))
	return err
}
