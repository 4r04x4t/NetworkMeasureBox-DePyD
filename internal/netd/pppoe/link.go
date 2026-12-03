package pppoe

import (
	"context"
	"crypto/md5" // #nosec G501 -- CHAP-MD5 (RFC 1994) is the protocol the access concentrator asks for
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net/netip"
	"slices"
	"time"

	"nmb/internal/clock"
)

// Chan carries the PPP control frames of one session: the protocol, then the packet. Recv
// waits a short while and answers ErrAgain when nothing came.
type Chan interface {
	Send(proto uint16, b []byte) error
	Recv() ([]byte, error)
}

// ErrAgain is a Recv that waited and got nothing.
var ErrAgain = errors.New("pppoe: nothing yet")

// The control plane's times (RFC 1661 4.6: restart timer 3 s, max-configure 10).
const (
	restartTime = 3 * time.Second
	maxConfig   = 10
	authWait    = 30 * time.Second
	echoEvery   = 30 * time.Second
	echoMissed  = 4
	maxMRU      = 1492
	minMRU      = 576
)

// Up is a session's negotiated result.
type Up struct {
	Local, Peer netip.Addr
	DNS         []netip.Addr
	MRU         int
}

// phases
const (
	phLCP = iota
	phAuth
	phIPCP
	phUp
)

// fsm is one Configure exchange: ours (the options we ask for) and the peer's.
type fsm struct {
	ours      []opt
	id        byte
	sent      clock.Mono
	tries     int
	ourAcked  bool
	peerAcked bool
}

// link is one session's control plane.
type link struct {
	ch       Chan
	clk      clock.Clock
	user     string
	pass     []byte
	magic    uint32
	mru      int
	auth     uint16 // the protocol the peer asked us to authenticate with; 0: none
	phase    int
	lcp      fsm
	ipcp     fsm
	authAt   clock.Mono
	authID   byte
	authTry  int
	up       Up
	lastEcho clock.Mono
	echoID   byte
	missed   int
	err      error
}

func newLink(ch Chan, clk clock.Clock, user string, pass []byte) *link {
	var m [4]byte
	_, _ = rand.Read(m[:])
	l := &link{ch: ch, clk: clk, user: user, pass: pass, magic: binary.BigEndian.Uint32(m[:]) | 1, mru: maxMRU}
	l.lcp.ours = []opt{{optMRU, u16(maxMRU)}, {optMagic, u32(l.magic)}}
	l.ipcp.ours = []opt{{optIPAddr, make([]byte, 4)}, {optDNS1, make([]byte, 4)}, {optDNS2, make([]byte, 4)}}
	return l
}

// negotiate runs LCP, the authentication and IPCP until the session is up.
func (l *link) negotiate(ctx context.Context) (Up, error) {
	l.sendConf(protoLCP, &l.lcp)
	for l.err == nil && l.phase != phUp {
		if err := ctx.Err(); err != nil {
			return Up{}, err
		}
		l.timers()
		l.step()
	}
	return l.up, l.err
}

// keep answers the peer and sends an echo every 30 s until the session ends.
func (l *link) keep(ctx context.Context) error {
	l.lastEcho = l.clk.Mono()
	for l.err == nil {
		if err := ctx.Err(); err != nil {
			l.terminate()
			return err
		}
		if l.clk.Mono().Sub(l.lastEcho) >= echoEvery {
			l.echo()
		}
		l.step()
	}
	return l.err
}

func (l *link) echo() {
	if l.missed >= echoMissed {
		l.fail("echo_timeout")
		return
	}
	l.missed++
	l.echoID++
	l.lastEcho = l.clk.Mono()
	_ = l.ch.Send(protoLCP, ctl{echoReq, l.echoID, u32(l.magic)}.build())
}

// terminate tells the peer the link ends (best effort, once).
func (l *link) terminate() {
	_ = l.ch.Send(protoLCP, ctl{termReq, 1, nil}.build())
}

func (l *link) fail(code string) {
	if l.err == nil {
		l.err = errors.New(code)
	}
}

func (l *link) step() {
	b, err := l.ch.Recv()
	switch {
	case errors.Is(err, ErrAgain):
		return
	case err != nil:
		l.fail("channel_closed")
		return
	case len(b) < 2:
		return
	}
	l.dispatch(binary.BigEndian.Uint16(b), b[2:])
}

func (l *link) dispatch(proto uint16, b []byte) {
	c, err := parseCtl(b)
	if err != nil {
		return
	}
	switch proto {
	case protoLCP:
		l.onLCP(c)
	case protoPAP:
		l.onPAP(c)
	case protoCHAP:
		l.onCHAP(c)
	case protoIPCP:
		l.onIPCP(c)
	default:
		if l.phase > phLCP {
			l.idNext()
			_ = l.ch.Send(protoLCP, ctl{protoRej, l.lcp.id, append(u16(proto), b...)}.build())
		}
	}
}

func (l *link) idNext() { l.lcp.id++ }

// timers resends what is due and fails a phase that took too long.
func (l *link) timers() {
	now := l.clk.Mono()
	switch l.phase {
	case phLCP:
		l.resend(protoLCP, &l.lcp, now, "lcp_timeout")
	case phIPCP:
		l.resend(protoIPCP, &l.ipcp, now, "ipcp_timeout")
	case phAuth:
		if now.Sub(l.authAt) >= authWait {
			l.fail("auth_timeout")
		} else if l.auth == protoPAP && now.Sub(l.authAt) >= time.Duration(l.authTry)*restartTime {
			l.sendPAP()
		}
	}
}

func (l *link) resend(proto uint16, f *fsm, now clock.Mono, code string) {
	if f.ourAcked || now.Sub(f.sent) < restartTime {
		return
	}
	if f.tries >= maxConfig {
		l.fail(code)
		return
	}
	l.sendConf(proto, f)
}

func (l *link) sendConf(proto uint16, f *fsm) {
	f.id++
	f.tries++
	f.sent = l.clk.Mono()
	_ = l.ch.Send(proto, ctl{confReq, f.id, buildOpts(f.ours)}.build())
}

// verdict of one option of the peer's request.
type verdict int

const (
	accept verdict = iota
	nak
	reject
)

// answerConf answers a Configure-Request with Ack, or Nak, or Reject (RFC 1661 5.2-5.4);
// true when acked.
func (l *link) answerConf(proto uint16, c ctl, check func(opt) (verdict, []byte)) bool {
	os, err := parseOpts(c.data)
	if err != nil {
		return false
	}
	var naks, rejs []opt
	for _, o := range os {
		switch v, val := check(o); v {
		case nak:
			naks = append(naks, opt{o.typ, val})
		case reject:
			rejs = append(rejs, o)
		}
	}
	switch {
	case len(rejs) > 0:
		_ = l.ch.Send(proto, ctl{confRej, c.id, buildOpts(rejs)}.build())
	case len(naks) > 0:
		_ = l.ch.Send(proto, ctl{confNak, c.id, buildOpts(naks)}.build())
	default:
		_ = l.ch.Send(proto, ctl{confAck, c.id, c.data}.build())
		return true
	}
	return false
}

// dropOpts removes the options the peer rejected from ours.
func dropOpts(ours []opt, rej []opt) []opt {
	return slices.DeleteFunc(ours, func(o opt) bool {
		return slices.ContainsFunc(rej, func(r opt) bool { return r.typ == o.typ })
	})
}

func (l *link) onLCP(c ctl) {
	switch c.code {
	case confReq:
		if l.phase > phLCP {
			l.fail("renegotiated") // the session starts over
			return
		}
		l.lcp.peerAcked = l.answerConf(protoLCP, c, l.checkLCP) || l.lcp.peerAcked
	case confAck, confNak, confRej:
		l.onOurConf(protoLCP, &l.lcp, c, l.nakLCP)
	case termReq:
		_ = l.ch.Send(protoLCP, ctl{termAck, c.id, nil}.build())
		l.fail("terminated")
	case termAck:
		l.fail("terminated")
	case echoReq:
		_ = l.ch.Send(protoLCP, ctl{echoReply, c.id, u32(l.magic)}.build())
	case echoReply:
		l.missed = 0
	}
	l.advance()
}

// onOurConf takes the peer's answer to our request.
func (l *link) onOurConf(proto uint16, f *fsm, c ctl, takeNak func([]opt)) {
	if c.id != f.id || f.ourAcked {
		return
	}
	os, err := parseOpts(c.data)
	if err != nil {
		return
	}
	switch c.code {
	case confAck:
		f.ourAcked = true
		return
	case confNak:
		takeNak(os)
	case confRej:
		f.ours = dropOpts(f.ours, os)
	}
	l.sendConf(proto, f)
}

func (l *link) checkLCP(o opt) (verdict, []byte) {
	switch o.typ {
	case optMRU, optACCM, optMagic:
		return accept, nil
	case optAuth:
		if len(o.val) == 2 && binary.BigEndian.Uint16(o.val) == protoPAP ||
			len(o.val) == 3 && binary.BigEndian.Uint16(o.val) == protoCHAP && o.val[2] == chapMD5 {
			l.auth = binary.BigEndian.Uint16(o.val)
			return accept, nil
		}
		return nak, []byte{0xc2, 0x23, chapMD5}
	}
	return reject, nil
}

func (l *link) nakLCP(os []opt) {
	for _, o := range os {
		if o.typ == optMRU && len(o.val) == 2 {
			l.mru = min(max(int(binary.BigEndian.Uint16(o.val)), minMRU), maxMRU)
			l.lcp.ours = setOpt(l.lcp.ours, optMRU, u16(uint16(l.mru))) // #nosec G115 -- 576..1492
		}
		if o.typ == optMagic {
			l.magic++ // a loop or a clash: another number
			l.lcp.ours = setOpt(l.lcp.ours, optMagic, u32(l.magic))
		}
	}
}

func setOpt(os []opt, typ byte, val []byte) []opt {
	for i := range os {
		if os[i].typ == typ {
			os[i].val = val
		}
	}
	return os
}

// advance moves to the next phase once both sides of LCP, the authentication or IPCP are done.
func (l *link) advance() {
	if l.phase == phLCP && l.lcp.ourAcked && l.lcp.peerAcked {
		l.phase, l.authAt, l.authTry = phAuth, l.clk.Mono(), 0
		switch l.auth {
		case 0:
			l.authed()
		case protoPAP:
			l.sendPAP()
		}
	}
	if l.phase == phIPCP && l.ipcp.ourAcked && l.ipcp.peerAcked {
		l.phase = phUp
		l.up.MRU = l.mru
	}
}

func (l *link) authed() {
	l.phase = phIPCP
	l.sendConf(protoIPCP, &l.ipcp)
}

func (l *link) sendPAP() {
	l.authTry++
	l.authID++
	d := append([]byte{byte(len(l.user))}, l.user...) // #nosec G115 -- checked to 255 by the plan
	d = append(d, byte(len(l.pass)))                  // #nosec G115 -- as above
	d = append(d, l.pass...)
	_ = l.ch.Send(protoPAP, ctl{1, l.authID, d}.build())
	clear(d)
}

func (l *link) onPAP(c ctl) {
	if l.phase != phAuth || l.auth != protoPAP || c.id != l.authID {
		return
	}
	switch c.code {
	case 2:
		l.authed()
	case 3:
		l.fail("auth_failed")
	}
}

func (l *link) onCHAP(c ctl) {
	if l.phase != phAuth || l.auth != protoCHAP {
		return
	}
	switch c.code {
	case 1: // Challenge: value-size, value, name
		if len(c.data) < 1 || int(c.data[0]) == 0 || int(c.data[0]) > len(c.data)-1 {
			return
		}
		h := md5.New() // #nosec G401 -- RFC 1994
		h.Write([]byte{c.id})
		h.Write(l.pass)
		h.Write(c.data[1 : 1+int(c.data[0])])
		d := append([]byte{16}, h.Sum(nil)...)
		_ = l.ch.Send(protoCHAP, ctl{2, c.id, append(d, l.user...)}.build())
	case 3:
		l.authed()
	case 4:
		l.fail("auth_failed")
	}
}

func (l *link) onIPCP(c ctl) {
	if l.phase < phIPCP {
		return
	}
	switch c.code {
	case confReq:
		if l.phase == phUp {
			l.fail("renegotiated")
			return
		}
		l.ipcp.peerAcked = l.answerConf(protoIPCP, c, l.checkIPCP) || l.ipcp.peerAcked
	case confAck:
		l.onOurConf(protoIPCP, &l.ipcp, c, nil)
		l.takeAck()
	case confNak:
		l.onOurConf(protoIPCP, &l.ipcp, c, l.nakIPCP)
	case confRej:
		if os, err := parseOpts(c.data); err == nil && slices.ContainsFunc(os, func(o opt) bool { return o.typ == optIPAddr }) {
			l.fail("ipcp_address_refused")
			return
		}
		l.onOurConf(protoIPCP, &l.ipcp, c, nil)
	case termReq:
		_ = l.ch.Send(protoIPCP, ctl{termAck, c.id, nil}.build())
		l.fail("terminated")
	}
	l.advance()
}

func addr4(b []byte) netip.Addr {
	if len(b) != 4 {
		return netip.Addr{}
	}
	return netip.AddrFrom4([4]byte(b))
}

func (l *link) checkIPCP(o opt) (verdict, []byte) {
	if a := addr4(o.val); o.typ == optIPAddr && a.IsValid() && !a.IsUnspecified() {
		l.up.Peer = a
		return accept, nil
	}
	return reject, nil
}

func (l *link) nakIPCP(os []opt) {
	for _, o := range os {
		if addr4(o.val).IsValid() && (o.typ == optIPAddr || o.typ == optDNS1 || o.typ == optDNS2) {
			l.ipcp.ours = setOpt(l.ipcp.ours, o.typ, o.val)
		}
	}
}

// takeAck takes our acked address and DNS servers; an address of 0.0.0.0 is no session.
func (l *link) takeAck() {
	if !l.ipcp.ourAcked {
		return
	}
	l.up.DNS = nil
	for _, o := range l.ipcp.ours {
		a := addr4(o.val)
		switch {
		case o.typ == optIPAddr:
			l.up.Local = a
		case a.IsValid() && !a.IsUnspecified():
			l.up.DNS = append(l.up.DNS, a)
		}
	}
	if !l.up.Local.IsValid() || l.up.Local.IsUnspecified() || !l.up.Local.IsGlobalUnicast() && !l.up.Local.IsPrivate() {
		l.fail("ipcp_no_address")
	}
}
