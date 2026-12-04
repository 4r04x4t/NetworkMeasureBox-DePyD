//go:build !router

package serve

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"time"

	"nmb/internal/adblock/wire"
)

// Bounds of the loops (brief N-12 4.1.2).
const (
	Workers    = 64
	queueLen   = 256
	MaxTCP     = 64
	firstByte  = 2 * time.Second
	idleTCP    = 10 * time.Second
	totalTCP   = 120 * time.Second
	perConn    = 128
	backoffMin = 10 * time.Millisecond
	backoffMax = time.Second
)

type packet struct {
	b    []byte
	from netip.AddrPort
}

// UDP answers on c until it is closed: one reader, a fixed pool of workers, a full queue drops.
// A read or write error never ends the loop; only a closed socket does (KF-0024).
func (h *Handler) UDP(ctx context.Context, c *net.UDPConn) {
	q := make(chan packet, queueLen)
	var wg sync.WaitGroup
	for range Workers {
		wg.Add(1)
		go func() { defer wg.Done(); h.work(ctx, c, q) }()
	}
	h.readUDP(ctx, c, q)
	close(q)
	wg.Wait()
}

func (h *Handler) work(ctx context.Context, c *net.UDPConn, q <-chan packet) {
	for p := range q {
		if out := h.AnswerFrom(ctx, p.b, false, p.from.Addr().Unmap()); out != nil {
			_, _ = c.WriteToUDPAddrPort(out, p.from)
		}
	}
}

func (h *Handler) readUDP(ctx context.Context, c *net.UDPConn, q chan<- packet) {
	buf := make([]byte, wire.MaxUDP+1)
	wait := backoffMin
	for {
		n, from, err := c.ReadFromUDPAddrPort(buf)
		switch {
		case errors.Is(err, net.ErrClosed) || ctx.Err() != nil:
			return
		case err != nil:
			if h.Clock.Sleep(ctx, wait) != nil {
				return
			}
			wait = min(2*wait, backoffMax)
			continue
		}
		wait = backoffMin
		if n > wire.MaxUDP {
			h.Stats.Dropped.Add(1) // cut by the kernel: dropped
			continue
		}
		if !h.admit(from.Addr()) {
			continue
		}
		select {
		case q <- packet{b: append([]byte(nil), buf[:n]...), from: from}:
		default:
			h.Stats.Dropped.Add(1)
		}
	}
}

// TCP accepts on l until it is closed: at most MaxTCP connections, each with the first-byte,
// idle, total and per-connection limits (RFC 7766).
func (h *Handler) TCP(ctx context.Context, l *net.TCPListener) {
	slots := make(chan struct{}, MaxTCP)
	var wg sync.WaitGroup
	defer wg.Wait()
	wait := backoffMin
	for {
		c, err := l.AcceptTCP()
		switch {
		case errors.Is(err, net.ErrClosed) || ctx.Err() != nil:
			return
		case err != nil:
			if h.Clock.Sleep(ctx, wait) != nil {
				return
			}
			wait = min(2*wait, backoffMax)
			continue
		}
		wait = backoffMin
		select {
		case slots <- struct{}{}:
		default:
			_ = c.Close()
			h.Stats.Dropped.Add(1)
			continue
		}
		wg.Add(1)
		go func() {
			defer func() { _ = c.Close(); <-slots; wg.Done() }()
			stop := context.AfterFunc(ctx, func() { _ = c.Close() })
			defer stop()
			h.conn(ctx, c)
		}()
	}
}

func (h *Handler) conn(ctx context.Context, c *net.TCPConn) {
	end := h.Clock.Wall().Add(totalTCP)
	peer := c.RemoteAddr().(*net.TCPAddr).AddrPort().Addr() // #nosec -- a TCP connection's peer
	next := firstByte
	var lenb [2]byte
	for range perConn {
		_ = c.SetDeadline(minTime(h.Clock.Wall().Add(next), end))
		if _, err := io.ReadFull(c, lenb[:]); err != nil {
			return
		}
		n := int(binary.BigEndian.Uint16(lenb[:]))
		if n < 12 {
			return
		}
		msg := make([]byte, n)
		if _, err := io.ReadFull(c, msg); err != nil {
			return
		}
		if !h.admit(peer) {
			continue
		}
		out := h.AnswerFrom(ctx, msg, true, peer.Unmap())
		if out == nil {
			continue
		}
		frame := binary.BigEndian.AppendUint16(make([]byte, 0, 2+len(out)), uint16(len(out))) // #nosec G115 -- packed to at most 65535
		if _, err := c.Write(append(frame, out...)); err != nil {
			return
		}
		next = idleTCP
	}
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}
