package proto

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// ErrProtocol marks a violation of the protocol by the peer.
var ErrProtocol = errors.New("iperf3 protocol error")

// CookieSize is the cookie's length on the wire: 36 characters and a NUL (iperf.h COOKIE_SIZE).
const CookieSize = 37

// cookieAlphabet is upstream's alphabet of 32 characters (iperf_util.c make_cookie).
const cookieAlphabet = "abcdefghijklmnopqrstuvwxyz234567"

// Cookie is the 37 bytes that name one test to the server.
type Cookie [CookieSize]byte

// NewCookie makes a cookie from random bytes: each of the 36 characters is a random byte modulo
// 32 (256 is a multiple of 32, so no character is more likely than another), then the NUL.
// fill must fill all of its buffer with random bytes or fail (the router passes kernrand.Read).
func NewCookie(fill func([]byte) error) (Cookie, error) {
	var c Cookie
	if err := fill(c[:CookieSize-1]); err != nil {
		return Cookie{}, fmt.Errorf("iperf3 cookie: %w", err)
	}
	for i := range CookieSize - 1 {
		c[i] = cookieAlphabet[c[i]%byte(len(cookieAlphabet))]
	}
	c[CookieSize-1] = 0
	return c, nil
}

// Valid reports whether the cookie has upstream's form.
func (c Cookie) Valid() bool {
	for i := range CookieSize - 1 {
		if !isCookieChar(c[i]) {
			return false
		}
	}
	return c[CookieSize-1] == 0
}

func isCookieChar(b byte) bool { return (b >= 'a' && b <= 'z') || (b >= '2' && b <= '7') }

// Frame limits (brief M-09 3.1 point 4 and 3.2): the parameters the server reads are at most
// 8 KiB (MAX_PARAMS_JSON_STRING); the results the client reads are bounded by the caller.
const (
	MaxParamsFrame = 8 << 10
	frameHeader    = 4
)

// ReadFrame reads one framed JSON object of at most max bytes. A zero length, a length over max
// and a short body are errors; the body is not parsed here.
func ReadFrame(r io.Reader, maxLen int) ([]byte, error) {
	var h [frameHeader]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(h[:])
	if maxLen <= 0 || n == 0 || uint64(n) > uint64(maxLen) { // #nosec G115 -- maxLen is positive here; a 64-bit compare cannot wrap on 32-bit CPUs
		return nil, fmt.Errorf("%w: frame of %d bytes (limit %d)", ErrProtocol, n, maxLen)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return body, nil
}

// WriteFrame writes one framed object in a single write.
func WriteFrame(w io.Writer, body []byte) error {
	if len(body) == 0 || uint64(len(body)) > uint64(^uint32(0)) {
		return fmt.Errorf("iperf3 frame of %d bytes cannot be sent", len(body))
	}
	buf := make([]byte, frameHeader+len(body))
	binary.BigEndian.PutUint32(buf, uint32(len(body))) // #nosec G115 -- bounded just above
	copy(buf[frameHeader:], body)
	_, err := w.Write(buf)
	return err
}

// ServerErrorReport is what follows a SERVER_ERROR state byte: iperf's error number and the
// server's errno. Servers 3.16-3.18 send only the number for an authentication failure and
// close (brief M-09 3.1 point 10), so ErrnoKnown may be false.
type ServerErrorReport struct {
	Number     int32
	Errno      int32
	ErrnoKnown bool
}

// ReadServerError reads the report after a SERVER_ERROR byte. A close right after the number
// is "errno unknown", not an error; a close before the number is an error.
func ReadServerError(r io.Reader) (ServerErrorReport, error) {
	var b [4]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return ServerErrorReport{}, err
	}
	rep := ServerErrorReport{Number: int32(binary.BigEndian.Uint32(b[:]))} // #nosec G115 -- a signed int32 on the wire
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return rep, nil
	}
	rep.Errno = int32(binary.BigEndian.Uint32(b[:])) // #nosec G115 -- a signed int32 on the wire
	rep.ErrnoKnown = true
	return rep, nil
}
