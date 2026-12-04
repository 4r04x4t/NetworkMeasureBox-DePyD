//go:build !router

package proxy

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"
)

// Stagger is the Happy Eyeballs delay between attempts (RFC 8305 5: 250 ms).
const Stagger = 250 * time.Millisecond

// DialFunc dials one address.
type DialFunc func(ctx context.Context, ap netip.AddrPort) (net.Conn, error)

// ErrNoTarget: no address passed the policy, or none answered.
var ErrNoTarget = errors.New("proxy: no allowed address")

// interleave puts IPv6 first and alternates families (RFC 8305 4).
func interleave(as []netip.Addr) []netip.Addr {
	var v6, v4 []netip.Addr
	for _, a := range as {
		if a.Is4() {
			v4 = append(v4, a)
		} else {
			v6 = append(v6, a)
		}
	}
	out := make([]netip.Addr, 0, len(as))
	for i := 0; i < len(v6) || i < len(v4); i++ {
		if i < len(v6) {
			out = append(out, v6[i])
		}
		if i < len(v4) {
			out = append(out, v4[i])
		}
	}
	return out
}

// happy dials the addresses with Happy Eyeballs: a new attempt every Stagger or as soon as one
// fails; the first connection wins, the others are closed.
func happy(ctx context.Context, dial DialFunc, as []netip.Addr, port uint16, after func(time.Duration) <-chan time.Time) (net.Conn, error) {
	as = interleave(as)
	if len(as) == 0 {
		return nil, ErrNoTarget
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type res struct {
		c   net.Conn
		err error
	}
	ch := make(chan res, len(as))
	next, running := 0, 0
	start := func() {
		a := as[next]
		next++
		running++
		go func() {
			c, err := dial(ctx, netip.AddrPortFrom(a, port))
			ch <- res{c, err}
		}()
	}
	start()
	var lastErr error = ErrNoTarget
	for running > 0 {
		var tick <-chan time.Time
		if next < len(as) {
			tick = after(Stagger)
		}
		select {
		case r := <-ch:
			running--
			if r.err == nil {
				cancel()
				go func(n int) { // close the losers
					for ; n > 0; n-- {
						if x := <-ch; x.c != nil {
							_ = x.c.Close()
						}
					}
				}(running)
				return r.c, nil
			}
			lastErr = r.err
			if next < len(as) {
				start()
			}
		case <-tick:
			start()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, lastErr
}
