package netns

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"os"

	"golang.org/x/sys/unix"
)

// ICMP echo over a datagram ("unprivileged") socket (icmp(7), RFC 792): the kernel sets the
// identifier and the checksum, and delivers only the replies to this socket's identifier.
const (
	icmpEchoRequest  = 8
	icmpEchoReply    = 0
	icmpHeaderLen    = 8
	maxEchoPayload   = 1400
	echoReadBufBytes = 2048
)

// OpenPing opens an IPv4 datagram ICMP socket in the node. It fails with EACCES when the node's
// ping_group_range does not contain the caller's gid (NoUnprivICMP, 5.4.2).
func (n *Node) OpenPing() (net.PacketConn, error) {
	var pc net.PacketConn
	err := n.Do(func() error {
		fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, unix.IPPROTO_ICMP)
		if err != nil {
			return fmt.Errorf("netns: ICMP datagram socket in %s: %w", n.name, err)
		}
		f := os.NewFile(uintptr(fd), "icmp") // #nosec G115 -- a descriptor is not negative
		defer func() { _ = f.Close() }()
		pc, err = net.FilePacketConn(f)
		return err
	})
	return pc, err
}

// echoRequest is an ICMP echo request with a sequence number and payload; identifier and
// checksum are left to the kernel. Fields are big-endian on the wire.
func echoRequest(seq uint16, payload []byte) []byte {
	b := make([]byte, icmpHeaderLen, icmpHeaderLen+len(payload))
	b[0] = icmpEchoRequest
	binary.BigEndian.PutUint16(b[6:], seq)
	return append(b, payload...)
}

// Ping sends count echo requests from the node to dst and returns how many replies came back
// before ctx ended (a real-time bound from tier.RealDeadline, never a result decider).
func (n *Node) Ping(ctx context.Context, dst netip.Addr, count int) (int, error) {
	if !dst.Is4() || count < 1 || count > 1000 {
		return 0, fmt.Errorf("netns: Ping(%v, %d): IPv4 and 1-1000 requests", dst, count)
	}
	pc, err := n.OpenPing()
	if err != nil {
		return 0, err
	}
	stop := context.AfterFunc(ctx, func() { _ = pc.Close() })
	defer stop()
	defer func() { _ = pc.Close() }()
	to := &net.UDPAddr{IP: dst.AsSlice()}
	for seq := 1; seq <= count; seq++ {
		if _, err := pc.WriteTo(echoRequest(uint16(seq), []byte("nmb-testbed")), to); err != nil { // #nosec G115 -- seq <= 1000
			return 0, fmt.Errorf("netns: echo request %d: %w", seq, err)
		}
	}
	return readReplies(pc, count), nil
}

func readReplies(pc net.PacketConn, count int) int {
	seen := map[uint16]bool{}
	buf := make([]byte, echoReadBufBytes)
	for len(seen) < count {
		k, _, err := pc.ReadFrom(buf)
		if err != nil {
			break // closed by the deadline
		}
		if k >= icmpHeaderLen && buf[0] == icmpEchoReply {
			seen[binary.BigEndian.Uint16(buf[6:])] = true
		}
	}
	return len(seen)
}
