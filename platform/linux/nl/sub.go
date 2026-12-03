package nl

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"

	"nmb/platform"
)

// Sub is a multicast subscription: a socket that receives the events of some groups. It has
// its own socket so a slow request never delays events and a lost event never mixes with an
// answer (brief N-01 5.3). One goroutine reads it.
type Sub struct {
	s      socket
	r      reader
	order  binary.ByteOrder
	proto  string
	rcvbuf int

	forged atomic.Uint64
}

// maxGroup is the largest multicast group number accepted (rtnetlink's are below 64, generic
// netlink assigns ids from 0x10 on; a value past this is a caller's error).
const maxGroup = 1 << 16

// Subscribe opens a subscription of the protocol to the groups (RTNLGRP_LINK, ... or the ids of
// a generic family's groups). rcvbuf is the kernel receive buffer asked for, in bytes (0: the
// kernel's default); SO_RCVBUFFORCE is tried first and needs CAP_NET_ADMIN, else SO_RCVBUF up to
// the system limit. The size the kernel set is in RcvBuf.
func Subscribe(proto int, groups []uint32, rcvbuf int) (*Sub, error) {
	for _, g := range groups {
		if g == 0 || g > maxGroup {
			return nil, &platform.Error{Op: "netlink subscribe", Object: protoName(proto), Code: "invalid",
				Reason: fmt.Sprintf("multicast group %d", g)}
		}
	}
	s, _, err := openSocket(proto)
	if err != nil {
		return nil, err
	}
	sub := &Sub{s: s, order: binary.NativeEndian, proto: protoName(proto)}
	sub.r = reader{s: s, forged: func() { sub.forged.Add(1) }}
	if err := sub.setup(s.fd, groups, rcvbuf); err != nil {
		_ = s.close()
		return nil, err
	}
	return sub, nil
}

func (sub *Sub) setup(fd int, groups []uint32, rcvbuf int) error {
	for _, g := range groups {
		if err := unix.SetsockoptInt(fd, unix.SOL_NETLINK, unix.NETLINK_ADD_MEMBERSHIP, int(g)); err != nil {
			return sysError("netlink subscribe", sub.proto, err)
		}
	}
	if rcvbuf > 0 {
		if unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RCVBUFFORCE, rcvbuf) != nil {
			if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RCVBUF, rcvbuf); err != nil {
				return sysError("netlink receive buffer", sub.proto, err)
			}
		}
	}
	got, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RCVBUF)
	if err != nil {
		return sysError("netlink receive buffer", sub.proto, err)
	}
	sub.rcvbuf = got
	return nil
}

// RcvBuf is the receive buffer the kernel set, in bytes (the kernel doubles the value asked
// for, for its bookkeeping); logged once by the owner (brief N-01 T-N01-02).
func (sub *Sub) RcvBuf() int { return sub.rcvbuf }

// Forged counts datagrams of senders other than the kernel that were dropped.
func (sub *Sub) Forged() uint64 { return sub.forged.Load() }

// Close closes the socket.
func (sub *Sub) Close() error { return sub.s.close() }

// ErrNoEvent says that no event came within the wait of Receive.
var ErrNoEvent = errors.New("nl: no event within the wait")

// Receive waits up to wait for the next datagram of events and returns its messages, in the
// kernel's order. ErrResync means events were lost (the receive buffer overflowed, ENOBUFS; or a
// datagram was cut or over MaxDatagram): the caller reads a full snapshot by a dump and goes on.
// ErrNoEvent means the wait passed; the caller checks whether it should stop and calls again.
func (sub *Sub) Receive(wait time.Duration) ([]Message, error) {
	if err := sub.s.setTimeout(wait); err != nil {
		return nil, sysError("netlink receive", sub.proto, err)
	}
	b, err := sub.r.next()
	switch {
	case errors.Is(err, errTimedOut):
		return nil, ErrNoEvent
	case errors.Is(err, unix.ENOBUFS), errors.Is(err, errTruncated), errors.Is(err, errTooLarge):
		return nil, ErrResync
	case err != nil:
		return nil, sysError("netlink receive", sub.proto, err)
	}
	msgs, err := ParseMessages(sub.order, b)
	if err != nil {
		return nil, ErrResync // a datagram that cannot be read lost its events
	}
	return msgs, nil
}
