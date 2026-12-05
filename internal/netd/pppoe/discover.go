package pppoe

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"time"

	"nmb/internal/clock"
)

// DiscConn is the discovery socket of the WAN link (EtherType 0x8863). Recv waits a short
// while and answers ErrAgain when nothing came; it gives the sender's MAC.
type DiscConn interface {
	Send(dst [6]byte, b []byte) error
	Recv() ([]byte, [6]byte, error)
	Close() error
}

// Peer is the access concentrator of a session.
type Peer struct {
	MAC [6]byte
	SID uint16
}

var broadcast = [6]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}

// discovery waits (RFC 2516 5: PADI and PADR resent with doubling waits).
const (
	discFirst = 2 * time.Second
	discTries = 5
)

// discover runs PADI, PADO, PADR and PADS: the first offer of the service (any when service
// is ""), then the session.
func discover(ctx context.Context, c DiscConn, clk clock.Clock, service string) (Peer, error) {
	uniq := make([]byte, 8)
	_, _ = rand.Read(uniq)
	base := []tag{{tagServiceName, []byte(service)}, {tagHostUniq, uniq}}
	padi := disc{code: codePADI, tags: base}.build()
	off, from, err := exchange(ctx, c, clk, broadcast, padi, discTries, func(d disc, _ [6]byte) bool { return offers(d, uniq, service) })
	if err != nil {
		return Peer{}, errors.New("pppoe_no_offer")
	}
	req := base
	for _, t := range []uint16{tagACCookie, tagRelayID} {
		if v, ok := off.get(t); ok {
			req = append(req, tag{t, v})
		}
	}
	ses, _, err := exchange(ctx, c, clk, from, disc{code: codePADR, tags: req}.build(), discTries, func(d disc, src [6]byte) bool {
		return d.code == codePADS && src == from && ownUniq(d, uniq)
	})
	switch {
	case err != nil:
		return Peer{}, errors.New("pppoe_no_session")
	case ses.failed() != "" || ses.sid == 0 || ses.sid == 0xffff:
		return Peer{}, errors.New("pppoe_session_refused")
	}
	return Peer{MAC: from, SID: ses.sid}, nil
}

// probeTries bound Answers: a PADI at 0 and 2 s, listening 6 s in all.
const probeTries = 2

// Answers tells whether a PPPoE server offers the service (any when service is "") on the
// link: PADI and PADO only, no session is asked for (auto mode's probe, package MODE-AUTO).
func Answers(ctx context.Context, c DiscConn, clk clock.Clock, service string) bool {
	uniq := make([]byte, 8)
	_, _ = rand.Read(uniq)
	padi := disc{code: codePADI, tags: []tag{{tagServiceName, []byte(service)}, {tagHostUniq, uniq}}}.build()
	_, _, err := exchange(ctx, c, clk, broadcast, padi, probeTries, func(d disc, _ [6]byte) bool { return offers(d, uniq, service) })
	return err == nil
}

// offers: a PADO for this host of the service asked for (any when service is ""), no error.
func offers(d disc, uniq []byte, service string) bool {
	sn, ok := d.get(tagServiceName)
	return d.code == codePADO && d.sid == 0 && ownUniq(d, uniq) && ok && (service == "" || string(sn) == service) && d.failed() == ""
}

func ownUniq(d disc, uniq []byte) bool {
	v, ok := d.get(tagHostUniq)
	return ok && bytes.Equal(v, uniq)
}

// exchange sends b to dst and waits for an answer that match takes, resending with doubling
// waits.
func exchange(ctx context.Context, c DiscConn, clk clock.Clock, dst [6]byte, b []byte, tries int, match func(disc, [6]byte) bool) (disc, [6]byte, error) {
	wait := discFirst
	for range tries {
		if err := c.Send(dst, b); err != nil {
			return disc{}, [6]byte{}, err
		}
		end := clk.Mono().Add(wait)
		for clk.Mono().Sub(end) < 0 {
			if err := ctx.Err(); err != nil {
				return disc{}, [6]byte{}, err
			}
			got, src, err := c.Recv()
			if errors.Is(err, ErrAgain) {
				continue
			}
			if err != nil {
				return disc{}, [6]byte{}, err
			}
			if d, err := parseDisc(got); err == nil && match(d, src) {
				return d, src, nil
			}
		}
		wait *= 2
	}
	return disc{}, [6]byte{}, errors.New("no answer")
}

// padt ends the session at the concentrator (best effort).
func padt(c DiscConn, p Peer) {
	_ = c.Send(p.MAC, disc{code: codePADT, sid: p.SID}.build())
}
