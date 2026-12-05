package pppoe

import (
	"encoding/binary"
	"errors"
)

// PPP protocols and control codes (RFC 1661 5, 1332, 1334, 1994).
const (
	protoIPv4 = 0x0021
	protoIPCP = 0x8021
	protoLCP  = 0xc021
	protoPAP  = 0xc023
	protoCHAP = 0xc223

	confReq   = 1
	confAck   = 2
	confNak   = 3
	confRej   = 4
	termReq   = 5
	termAck   = 6
	codeRej   = 7
	protoRej  = 8
	echoReq   = 9
	echoReply = 10
	discard   = 11

	optMRU   = 1
	optACCM  = 2
	optAuth  = 3
	optMagic = 5
	optPFC   = 7
	optACFC  = 8

	optIPAddr = 3
	optDNS1   = 129
	optDNS2   = 131

	chapMD5 = 5
)

// ctl is one control packet: code, id and data (the options of a Configure packet).
type ctl struct {
	code, id byte
	data     []byte
}

var errCtl = errors.New("pppoe: malformed control packet")

func parseCtl(b []byte) (ctl, error) {
	if len(b) < 4 {
		return ctl{}, errCtl
	}
	n := int(binary.BigEndian.Uint16(b[2:]))
	if n < 4 || n > len(b) {
		return ctl{}, errCtl
	}
	return ctl{code: b[0], id: b[1], data: b[4:n]}, nil
}

func (c ctl) build() []byte {
	b := make([]byte, 4, 4+len(c.data))
	b[0], b[1] = c.code, c.id
	binary.BigEndian.PutUint16(b[2:], uint16(4+len(c.data))) // #nosec G115 -- < 1500
	return append(b, c.data...)
}

// opt is one Configure option.
type opt struct {
	typ byte
	val []byte
}

func parseOpts(b []byte) ([]opt, error) {
	var out []opt
	for len(b) > 0 {
		if len(b) < 2 || b[1] < 2 || int(b[1]) > len(b) {
			return nil, errCtl
		}
		out = append(out, opt{b[0], b[2:b[1]]})
		b = b[b[1]:]
	}
	return out, nil
}

func buildOpts(os []opt) []byte {
	var b []byte
	for _, o := range os {
		b = append(b, o.typ, byte(2+len(o.val))) // #nosec G115 -- option values are short
		b = append(b, o.val...)
	}
	return b
}

func u16(v uint16) []byte { return binary.BigEndian.AppendUint16(nil, v) }
func u32(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }

// frame is a PPP frame as the kernel's channel gives it: the protocol, then the packet.
func frame(proto uint16, b []byte) []byte { return append(u16(proto), b...) }
