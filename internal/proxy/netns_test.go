//go:build !router

package proxy

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
)

// The addresses of the proxy bed: the box's LAN and WAN side and the server behind the uplink.
var (
	bedLAN = reserved.IPv4(reserved.BlockISP, 1)
	bedWAN = reserved.IPv4(reserved.BlockBoxWAN, 2)
	bedISP = reserved.IPv4(reserved.BlockBoxWAN, 1)
)

const (
	bedSitePort  = 443
	tunnelClosed = "closed"
	tunnelOK     = "HTTP/1.1 200 Connection Established|hello\n"
)

// TestListenOnlyOwnerNets: with the LAN segment published, a LAN client tunnels through the
// proxy to a server behind the uplink; the uplink side reaches no proxy port, neither on the
// WAN address nor on the LAN address through the uplink link.
func TestListenOnlyOwnerNets(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		box, cl, isp := b.Node("box"), b.Node("cl"), b.Node("isp")
		b.Cable(box, "lan0", cl, "c0")
		b.Cable(box, "wan0", isp, "i0")
		b.Addr(box, "lan0", netip.PrefixFrom(bedLAN, 24))
		b.Addr(cl, "c0", netip.PrefixFrom(reserved.IPv4(reserved.BlockISP, 50), 24))
		b.Addr(box, "wan0", netip.PrefixFrom(bedWAN, 24))
		b.Addr(isp, "i0", netip.PrefixFrom(bedISP, 24))
		echoServer(t, isp)
		h := hashOf(t, "pw")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		v := bedService(t, box, h)
		if code := v.Apply(ctx, Settings{Enabled: true, Port: DefaultPort, User: "owner", Hash: h, Ports: DefaultPorts}); code != "" {
			t.Fatal(code)
		}
		if v.Status().Listening != 1 {
			t.Fatalf("%+v", v.Status())
		}
		if got := tunnel(cl, bedLAN); got != tunnelOK {
			t.Fatalf("LAN client: %q", got)
		}
		if got := tunnel(isp, bedWAN); got != tunnelClosed {
			t.Fatalf("the WAN address answered: %q", got)
		}
		b.Route(isp, netip.PrefixFrom(bedLAN, 32), bedWAN)
		if got := tunnel(isp, bedLAN); got != tunnelClosed {
			t.Fatalf("the LAN address answered through the uplink: %q", got)
		}
		_ = v.Apply(ctx, Settings{Port: DefaultPort, User: "owner", Hash: h, Ports: DefaultPorts})
		if v.Status().Listening != 0 || tunnel(cl, bedLAN) != tunnelClosed {
			t.Fatal("still listening when off")
		}
	})
}

// echoServer echoes every connection to the site port in node n until the test ends.
func echoServer(t *testing.T, n *netns.Node) {
	t.Helper()
	var echo net.Listener
	if err := n.Do(func() (err error) {
		echo, err = net.Listen("tcp", netip.AddrPortFrom(bedISP, bedSitePort).String())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = echo.Close() })
	go acceptEcho(echo)
}

func acceptEcho(l net.Listener) {
	for c, err := l.Accept(); err == nil; c, err = l.Accept() {
		go func() { _, _ = io.Copy(c, c); _ = c.Close() }()
	}
}

// bedService is the proxy service of the box node, publishing only the LAN segment.
func bedService(t *testing.T, box *netns.Node, h string) *Service {
	srv := &Server{Creds: func() Credentials { return Credentials{User: "owner", Hash: h} }, Ports: func() []uint16 { return DefaultPorts },
		Now: time.Now, After: time.After, Own: func() []netip.Addr { return []netip.Addr{bedLAN, bedWAN} },
		Allow: func(a netip.Addr, own []netip.Addr) bool { // the bed's "internet" is a documentation block
			return reserved.BoxWAN().Contains(a) && a != own[1] || Allowed(a, own)
		},
		Resolve: func(context.Context, string) ([]netip.Addr, error) { return []netip.Addr{bedISP}, nil },
		Dial: func(ctx context.Context, ap netip.AddrPort) (c net.Conn, err error) {
			err = box.Do(func() (e error) { var d net.Dialer; c, e = d.DialContext(ctx, "tcp", ap.String()); return e })
			return c, err
		}}
	v := &Service{Server: srv, Store: Store{Dir: t.TempDir()},
		Segments: func() []Segment { return []Segment{{Link: "lan0", Addr: bedLAN}} },
		Bind: func(ctx context.Context, sg Segment, port uint16) (ln net.Listener, err error) {
			err = box.Do(func() (e error) { ln, e = BindTo(ctx, sg, port); return e })
			return ln, err
		},
		Tick: func() <-chan time.Time { return nil }}
	v.Load()
	return v
}

// tunnel opens a CONNECT tunnel from node n through the proxy at addr and returns the status
// line and the echoed line, or tunnelClosed when the port does not answer.
func tunnel(n *netns.Node, at netip.Addr) string {
	got := tunnelClosed
	_ = n.Do(func() error {
		c, err := net.DialTimeout("tcp", netip.AddrPortFrom(at, DefaultPort).String(), time.Second)
		if err != nil {
			return nil
		}
		defer func() { _ = c.Close() }()
		got = connectEcho(c)
		return nil
	})
	return got
}

func connectEcho(c net.Conn) string {
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(c, "CONNECT site.test:443 HTTP/1.1\r\n"+auth("owner", "pw")+"\r\n")
	r := bufio.NewReader(c)
	line, _ := r.ReadString('\n')
	_, _ = r.ReadString('\n')
	_, _ = io.WriteString(c, "hello\n")
	echoed, _ := r.ReadString('\n')
	return strings.TrimSpace(line) + "|" + echoed
}
