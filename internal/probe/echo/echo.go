// Package echo builds ICMP echo requests and parses echo replies for the probe (package M-01,
// brief docs/briefs/M-01.md 3.4.2, 3.4.3; RFC 792 for IPv4, RFC 4443 4.1-4.2 for IPv6). It is
// pure: no socket, no clock. The probe uses datagram ("ping") sockets only, so the kernel keeps
// the identifier (the socket's port) and fills the checksum: a request is built with both 0,
// and a reply comes without an IP header.
//
// The 56-byte payload (Python's size, icmp.py@ad3758c:35) carries a 16-byte token that ties a
// reply to one request: bytes 0-7 a per-process nonce, 8-11 the socket generation, 12-15 the
// request counter. Bytes 16-23 hold the send wall time in ns for diagnosis only, never for a
// round trip (Python does take its RTT from there; correct is that the payload decides
// nothing about timing, brief 3.4.3). Bytes 24-55 are the pattern i mod 256 (Python's pattern).
// All fields are big-endian.
//
// The parse is written by hand instead of with golang.org/x/net/icmp: the router build links
// no x/net (docs/briefs/M-01-notes.md, decision D2); the format is eight header bytes.
package echo

import (
	"encoding/binary"
	"errors"
)

// Sizes of the message (brief 3.4.2).
const (
	HeaderLen  = 8
	PayloadLen = 56
	MsgLen     = HeaderLen + PayloadLen
	// TokenLen is the part of the payload a reply must give back unchanged.
	TokenLen = 16
	// MinReplyLen is the shortest datagram that can be a reply to one of our requests.
	MinReplyLen = HeaderLen + TokenLen + 8
	// patternOff is where the fixed pattern starts in the payload.
	patternOff = 24
	wallOff    = 16
)

// ICMP types and the code of an echo (RFC 792, RFC 4443).
const (
	TypeEchoRequest4 = 8
	TypeEchoReply4   = 0
	TypeEchoRequest6 = 128
	TypeEchoReply6   = 129
	codeEcho         = 0
)

// Family is the address family of a socket and its messages.
type Family uint8

// The two families.
const (
	V4 Family = 4
	V6 Family = 6
)

// Token is what ties a reply to the request it answers.
type Token struct {
	Nonce   uint64
	Gen     uint32
	Counter uint32
}

// Reply is a parsed echo reply.
type Reply struct {
	ID, Seq uint16
	Token   Token
}

// Errors of Parse; the caller counts them as foreign datagrams.
var (
	ErrShort    = errors.New("echo: datagram shorter than a reply to a probe request")
	ErrNotReply = errors.New("echo: not an echo reply")
	ErrBadCode  = errors.New("echo: echo reply with a code other than 0")
	ErrFamily   = errors.New("echo: unknown family")
)

// Build writes the echo request of seq and tok into dst, which must hold MsgLen bytes, and
// returns dst[:MsgLen]. The identifier and checksum are 0: the kernel sets both.
func Build(dst []byte, fam Family, seq uint16, tok Token, wallNs int64) ([]byte, error) {
	typ, err := requestType(fam)
	if err != nil {
		return nil, err
	}
	if len(dst) < MsgLen {
		return nil, ErrShort
	}
	b := dst[:MsgLen]
	b[0], b[1] = typ, codeEcho
	binary.BigEndian.PutUint16(b[2:], 0)
	binary.BigEndian.PutUint16(b[4:], 0)
	binary.BigEndian.PutUint16(b[6:], seq)
	p := b[HeaderLen:]
	binary.BigEndian.PutUint64(p[0:], tok.Nonce)
	binary.BigEndian.PutUint32(p[8:], tok.Gen)
	binary.BigEndian.PutUint32(p[12:], tok.Counter)
	binary.BigEndian.PutUint64(p[wallOff:], uint64(wallNs)) // #nosec G115 -- the bit pattern of a diagnostic value
	for i := patternOff; i < PayloadLen; i++ {
		p[i] = byte(i - patternOff) // #nosec G115 G602 -- i < PayloadLen (56): a byte, inside p of PayloadLen bytes
	}
	return b, nil
}

// Parse reads an echo reply of the family. It accepts only a reply that is long enough to
// carry the token (brief 3.4.3: at least 8 + 24 bytes), of the reply type and code 0. Python
// accepts a reply without payload and one of any code (parse_echo_reply, icmp.py@ad3758c:61-85);
// correct is that neither can answer one of the probe's requests.
func Parse(b []byte, fam Family) (Reply, error) {
	want, err := replyType(fam)
	if err != nil {
		return Reply{}, err
	}
	if len(b) < HeaderLen || b[0] != want {
		if len(b) < HeaderLen {
			return Reply{}, ErrShort
		}
		return Reply{}, ErrNotReply
	}
	if b[1] != codeEcho {
		return Reply{}, ErrBadCode
	}
	if len(b) < MinReplyLen {
		return Reply{}, ErrShort
	}
	p := b[HeaderLen:]
	return Reply{
		ID:  binary.BigEndian.Uint16(b[4:]),
		Seq: binary.BigEndian.Uint16(b[6:]),
		Token: Token{Nonce: binary.BigEndian.Uint64(p[0:]), Gen: binary.BigEndian.Uint32(p[8:]),
			Counter: binary.BigEndian.Uint32(p[12:])},
	}, nil
}

func requestType(fam Family) (byte, error) {
	switch fam {
	case V4:
		return TypeEchoRequest4, nil
	case V6:
		return TypeEchoRequest6, nil
	}
	return 0, ErrFamily
}

func replyType(fam Family) (byte, error) {
	switch fam {
	case V4:
		return TypeEchoReply4, nil
	case V6:
		return TypeEchoReply6, nil
	}
	return 0, ErrFamily
}
