//go:build !router

package cloudflare

import "math/bits"

// maxCheckpoints: above it the list is trimmed below the acknowledged offset (brief 4.8).
const maxCheckpoints = 4096

// checkpoint is one (wire offset, body offset) pair after a write above TLS returned.
type checkpoint struct{ wire, body uint64 }

// upCount maps an acknowledged wire offset of one connection to body bytes: the last
// checkpoint at or below it plus linear interpolation into the next write. TLS record overhead
// and request heads are so taken out (M06-R5).
type upCount struct {
	cps   []checkpoint
	total uint64 // body bytes written on the connection
}

func (u *upCount) add(n uint64) { u.total += n }

// check appends a pair; a pair equal in wire offset to the last replaces it.
func (u *upCount) check(wire, body uint64) {
	if n := len(u.cps); n > 0 && u.cps[n-1].wire == wire {
		u.cps[n-1].body = body
		return
	}
	u.cps = append(u.cps, checkpoint{wire, body})
}

// body is the body offset of the acknowledged wire offset a.
func (u *upCount) body(a uint64) uint64 {
	n := len(u.cps)
	if n == 0 {
		return 0
	}
	// last checkpoint at or below a
	lo, hi := 0, n
	for lo < hi {
		m := (lo + hi) / 2
		if u.cps[m].wire <= a {
			lo = m + 1
		} else {
			hi = m
		}
	}
	if lo == 0 {
		return 0 // below the first checkpoint: handshake or head bytes only
	}
	c := u.cps[lo-1]
	if lo == n {
		return c.body
	}
	next := u.cps[lo]
	dw, db := next.wire-c.wire, next.body-c.body
	h, l := bits.Mul64(a-c.wire, db)
	q, _ := bits.Div64(h, l, dw) // (a-c.wire) < dw, so h < dw
	return c.body + q
}

// trim drops checkpoints below the one at or below a (they can no longer be asked).
func (u *upCount) trim(a uint64) {
	i := 0
	for i+1 < len(u.cps) && u.cps[i+1].wire <= a {
		i++
	}
	u.cps = append(u.cps[:0], u.cps[i:]...)
}
