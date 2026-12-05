package pppoe

import (
	"bytes"
	"crypto/md5" // #nosec G501 -- CHAP-MD5 of the fake concentrator
	"encoding/binary"
	"net/netip"
	"sync"
)

// fakeAC is an access concentrator for the tests: discovery, LCP with PAP or CHAP-MD5, IPCP
// giving local, peer and two DNS servers, echo, terminate, and the IPv4 frames it got.
type fakeAC struct {
	mu       sync.Mutex
	mac      [6]byte
	sid      uint16
	service  string
	auth     uint16
	user     string
	pass     string
	local    netip.Addr
	peer     netip.Addr
	dns      [2]netip.Addr
	silent   bool
	noEcho   bool
	echoData bool // send each IPv4 packet back with its addresses and ports swapped
	toDisc   func(dst [6]byte, b []byte)
	toPPP    func(proto uint16, b []byte)
	asked    bool
	lcpOpen  bool
	authed   bool
	events   []string
	data     [][]byte
}

func (a *fakeAC) note(s string) { a.events = append(a.events, s) }

// onDisc takes a discovery packet from src.
func (a *fakeAC) onDisc(b []byte, src [6]byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	d, err := parseDisc(b)
	if err != nil || a.silent {
		return
	}
	uniq, _ := d.get(tagHostUniq)
	tags := []tag{{tagServiceName, []byte(a.service)}, {tagACName, []byte("fake-ac")}, {tagHostUniq, uniq}}
	switch d.code {
	case codePADI:
		a.note("padi")
		a.toDisc(src, disc{code: codePADO, tags: append(tags, tag{tagACCookie, []byte("cookie")})}.build())
	case codePADR:
		if c, _ := d.get(tagACCookie); string(c) != "cookie" {
			return
		}
		a.note("padr")
		a.toDisc(src, disc{code: codePADS, sid: a.sid, tags: tags}.build())
	case codePADT:
		a.note("padt")
	}
}

// onPPP takes a session frame from the box.
func (a *fakeAC) onPPP(proto uint16, b []byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if proto == protoIPv4 {
		a.data = append(a.data, append([]byte(nil), b...))
		if a.echoData {
			a.toPPP(protoIPv4, swapped(b))
		}
		return
	}
	c, err := parseCtl(b)
	if err != nil {
		return
	}
	switch proto {
	case protoLCP:
		a.lcp(c)
	case protoPAP:
		a.pap(c)
	case protoCHAP:
		a.chap(c)
	case protoIPCP:
		a.ipcp(c)
	default:
		a.note("proto " + string(rune('0'+proto%10)))
	}
}

func (a *fakeAC) lcp(c ctl) {
	switch c.code {
	case confReq:
		a.toPPP(protoLCP, ctl{confAck, c.id, c.data}.build())
		if !a.asked {
			a.asked = true
			os := []opt{{optMRU, u16(1492)}, {optMagic, u32(0x12345678)}}
			if a.auth == protoPAP {
				os = append(os, opt{optAuth, u16(protoPAP)})
			} else if a.auth == protoCHAP {
				os = append(os, opt{optAuth, []byte{0xc2, 0x23, chapMD5}})
			}
			a.toPPP(protoLCP, ctl{confReq, 1, buildOpts(os)}.build())
		}
	case confAck:
		a.lcpOpen = true
		a.note("lcp open")
		a.afterLCP()
	case echoReq:
		if !a.noEcho {
			a.toPPP(protoLCP, ctl{echoReply, c.id, u32(0x12345678)}.build())
		}
	case termReq:
		a.note("terminate")
		a.toPPP(protoLCP, ctl{termAck, c.id, nil}.build())
	case protoRej:
		a.note("protocol reject")
	}
}

func (a *fakeAC) afterLCP() {
	switch a.auth {
	case 0:
		a.startIPCP()
	case protoCHAP:
		a.toPPP(protoCHAP, ctl{1, 7, append([]byte{16}, bytes.Repeat([]byte{0x5a}, 16)...)}.build())
	}
}

func (a *fakeAC) pap(c ctl) {
	if c.code != 1 || len(c.data) < 2 {
		return
	}
	ul := int(c.data[0])
	user, rest := string(c.data[1:1+ul]), c.data[1+ul:]
	if user == a.user && string(rest[1:1+int(rest[0])]) == a.pass {
		a.toPPP(protoPAP, ctl{2, c.id, []byte{0}}.build())
		a.authed = true
		a.startIPCP()
		return
	}
	a.toPPP(protoPAP, ctl{3, c.id, []byte{0}}.build())
}

func (a *fakeAC) chap(c ctl) {
	if c.code != 2 || len(c.data) < 17 {
		return
	}
	h := md5.Sum(append(append([]byte{c.id}, a.pass...), bytes.Repeat([]byte{0x5a}, 16)...)) // #nosec G401 -- RFC 1994
	if bytes.Equal(c.data[1:17], h[:]) && string(c.data[17:]) == a.user {
		a.toPPP(protoCHAP, ctl{3, c.id, nil}.build())
		a.authed = true
		a.startIPCP()
		return
	}
	a.toPPP(protoCHAP, ctl{4, c.id, nil}.build())
}

func (a *fakeAC) startIPCP() {
	a.toPPP(protoIPCP, ctl{confReq, 1, buildOpts([]opt{{optIPAddr, a.peer.AsSlice()}})}.build())
}

func (a *fakeAC) ipcp(c ctl) {
	if c.code != confReq {
		if c.code == confAck {
			a.note("ipcp acked")
		}
		return
	}
	os, _ := parseOpts(c.data)
	want := map[byte]netip.Addr{optIPAddr: a.local, optDNS1: a.dns[0], optDNS2: a.dns[1]}
	var naks []opt
	for _, o := range os {
		if w, ok := want[o.typ]; ok && addr4(o.val) != w {
			naks = append(naks, opt{o.typ, w.AsSlice()})
		}
	}
	if len(naks) > 0 {
		a.toPPP(protoIPCP, ctl{confNak, c.id, buildOpts(naks)}.build())
		return
	}
	a.toPPP(protoIPCP, ctl{confAck, c.id, c.data}.build())
	a.note("ipcp up")
}

// terminate ends the session from the concentrator's side.
func (a *fakeAC) terminate() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.toPPP(protoLCP, ctl{termReq, 9, nil}.build())
}

func (a *fakeAC) seen() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.events...)
}

// swapped is an IPv4 UDP packet sent back: source and destination address and port exchanged.
// Both checksums stay right (their sums do not depend on the order).
func swapped(b []byte) []byte {
	out := append([]byte(nil), b...)
	if len(out) < 28 || out[0]>>4 != 4 || out[9] != 17 {
		return out
	}
	h := int(out[0]&0x0f) * 4
	copy(out[12:16], b[16:20])
	copy(out[16:20], b[12:16])
	if len(out) >= h+4 {
		copy(out[h:h+2], b[h+2:h+4])
		copy(out[h+2:h+4], b[h:h+2])
	}
	return out
}

var _ = binary.BigEndian
