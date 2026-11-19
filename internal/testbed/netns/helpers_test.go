package netns_test

import (
	"context"
	"io"
	"net"
	"net/netip"
	"testing"

	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

// tcpServe accepts connections at the address in the node until the test ends; each connection
// is answered with its first bytes and closed.
func tcpServe(t *testing.T, n *netns.Node, at netip.AddrPort) {
	t.Helper()
	var l net.Listener
	if err := n.Do(func() (err error) { l, err = net.Listen("tcp", at.String()); return err }); err != nil {
		t.Fatalf("listening at %v in %s: %v", at, n.Name(), err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go answerTwo(c)
		}
	}()
}

func answerTwo(c net.Conn) {
	defer func() { _ = c.Close() }()
	_, _ = io.CopyN(c, c, 2)
}

// tcpDial connects from the node to the address and exchanges two bytes; a reset is the error.
func tcpDial(t *testing.T, n *netns.Node, to netip.AddrPort) error {
	t.Helper()
	ctx := tier.RealDeadline(t, hangLimit)
	var c net.Conn
	err := n.Do(func() (err error) {
		var d net.Dialer
		c, err = d.DialContext(ctx, "tcp", to.String())
		return err
	})
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Write([]byte("hi")); err != nil {
		return err
	}
	_, err = io.ReadFull(c, make([]byte, 2))
	return err
}

// udpEcho answers every datagram at the address in the node until the test ends.
func udpEcho(t *testing.T, n *netns.Node, at netip.AddrPort) {
	t.Helper()
	var pc net.PacketConn
	if err := n.Do(func() (err error) { pc, err = net.ListenPacket("udp", at.String()); return err }); err != nil {
		t.Fatalf("UDP at %v in %s: %v", at, n.Name(), err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			k, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = pc.WriteTo(buf[:k], from)
		}
	}()
}

// udpAsk sends one datagram from the node to the address on a connected socket and waits for the
// answer; a "port unreachable" comes back as ECONNREFUSED.
func udpAsk(t *testing.T, n *netns.Node, to netip.AddrPort) error {
	t.Helper()
	var c net.Conn
	if err := n.Do(func() (err error) { c, err = net.Dial("udp", to.String()); return err }); err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	stop := context.AfterFunc(tier.RealDeadline(t, hangLimit), func() { _ = c.Close() })
	defer stop()
	if _, err := c.Write([]byte("question")); err != nil {
		return err
	}
	_, err := c.Read(make([]byte, 64))
	return err
}
