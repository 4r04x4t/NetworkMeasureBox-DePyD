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

// TestListenOnlyOwnerNets: with the LAN segment published, a LAN client tunnels through the
// proxy to a server behind the uplink; the uplink side reaches no proxy port, neither on the
// WAN address nor on the LAN address through the uplink link.
func TestListenOnlyOwnerNets(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		box, cl, isp := b.Node("box"), b.Node("cl"), b.Node("isp")
		b.Cable(box, "lan0", cl, "c0")
		b.Cable(box, "wan0", isp, "i0")
		lanIP, wanIP, ispIP := reserved.IPv4(reserved.BlockISP, 1), reserved.IPv4(reserved.BlockBoxWAN, 2), reserved.IPv4(reserved.BlockBoxWAN, 1)
		b.Addr(box, "lan0", netip.PrefixFrom(lanIP, 24))
		b.Addr(cl, "c0", netip.PrefixFrom(reserved.IPv4(reserved.BlockISP, 50), 24))
		b.Addr(box, "wan0", netip.PrefixFrom(wanIP, 24))
		b.Addr(isp, "i0", netip.PrefixFrom(ispIP, 24))
		var echo net.Listener
		if err := isp.Do(func() (err error) { echo, err = net.Listen("tcp", netip.AddrPortFrom(ispIP, 443).String()); return err }); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = echo.Close() }()
		go func() {
			for {
				c, err := echo.Accept()
				if err != nil {
					return
				}
				go func() { _, _ = io.Copy(c, c); _ = c.Close() }()
			}
		}()
		h := hashOf(t, "pw")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		srv := &Server{Creds: func() Credentials { return Credentials{User: "owner", Hash: h} }, Ports: func() []uint16 { return DefaultPorts },
			Now: time.Now, After: time.After, Own: func() []netip.Addr { return []netip.Addr{lanIP, wanIP} },
			Allow: func(a netip.Addr, own []netip.Addr) bool { // the bed's "internet" is a documentation block
				return reserved.BoxWAN().Contains(a) && a != own[1] || Allowed(a, own)
			},
			Resolve: func(context.Context, string) ([]netip.Addr, error) { return []netip.Addr{ispIP}, nil },
			Dial: func(ctx context.Context, ap netip.AddrPort) (c net.Conn, err error) {
				err = box.Do(func() (e error) { var d net.Dialer; c, e = d.DialContext(ctx, "tcp", ap.String()); return e })
				return c, err
			}}
		v := &Service{Server: srv, Store: Store{Dir: t.TempDir()},
			Segments: func() []Segment { return []Segment{{Link: "lan0", Addr: lanIP}} },
			Bind: func(ctx context.Context, sg Segment, port uint16) (ln net.Listener, err error) {
				err = box.Do(func() (e error) { ln, e = BindTo(ctx, sg, port); return e })
				return ln, err
			},
			Tick: func() <-chan time.Time { return nil }}
		v.Load()
		if code := v.Apply(ctx, Settings{Enabled: true, Port: DefaultPort, User: "owner", Hash: h, Ports: DefaultPorts}); code != "" {
			t.Fatal(code)
		}
		if v.Status().Listening != 1 {
			t.Fatalf("%+v", v.Status())
		}
		tunnel := func(n *netns.Node, at netip.Addr) string {
			var got string
			_ = n.Do(func() error {
				c, err := net.DialTimeout("tcp", netip.AddrPortFrom(at, DefaultPort).String(), time.Second)
				if err != nil {
					got = "closed"
					return nil
				}
				defer func() { _ = c.Close() }()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				_, _ = io.WriteString(c, "CONNECT site.test:443 HTTP/1.1\r\n"+auth("owner", "pw")+"\r\n")
				r := bufio.NewReader(c)
				line, _ := r.ReadString('\n')
				_, _ = r.ReadString('\n')
				_, _ = io.WriteString(c, "hello\n")
				echoed, _ := r.ReadString('\n')
				got = strings.TrimSpace(line) + "|" + echoed
				return nil
			})
			return got
		}
		if got := tunnel(cl, lanIP); got != "HTTP/1.1 200 Connection Established|hello\n" {
			t.Fatalf("LAN client: %q", got)
		}
		if got := tunnel(isp, wanIP); got != "closed" {
			t.Fatalf("the WAN address answered: %q", got)
		}
		b.Route(isp, netip.PrefixFrom(lanIP, 32), wanIP)
		if got := tunnel(isp, lanIP); got != "closed" {
			t.Fatalf("the LAN address answered through the uplink: %q", got)
		}
		_ = v.Apply(ctx, Settings{Port: DefaultPort, User: "owner", Hash: h, Ports: DefaultPorts})
		if v.Status().Listening != 0 || tunnel(cl, lanIP) != "closed" {
			t.Fatal("still listening when off")
		}
	})
}
