//go:build !router

// Package rmbt is the RMBT test-server protocol of RTR-NetTest (package M-08, brief M-08 section
// 9.1, the M-16 part of the split D11), implemented from the RMBT specification 1.1.1: the
// connection with its HTTP upgrade, greeting and token, the line grammar, the chunk streams of
// the pretests, the latency, the download and the upload, and the rate of the specification's
// formula. It knows nothing of NMB's database or configuration. Nothing is copied from RTR's
// code; the specification and RTR's reference clients were read as behaviour (brief 6.2).
package rmbt

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// Limits of the protocol (brief M-08 4.2, 11; server rmbtd.c MAX_LINE_LENGTH, MIN/MAX_CHUNK_SIZE).
const (
	MaxLine    = 1024    // longest line either way, the ending not counted
	MinChunk   = 4096    // smallest chunk the specification allows
	MaxChunk   = 4 << 20 // largest chunk
	readBuf    = 64 << 10
	writeBuf   = 64 << 10
	upgradeMax = 8 << 10 // the whole upgrade answer
	maxToken   = 512
	// ProtocolVersion is the version the upgrade request names (RTR's clients send their own;
	// the server accepts any).
	ProtocolVersion = "1.3.0"
)

// The end bytes of a chunk (specification "Termination byte").
const (
	endMore = 0x00
	endLast = 0xFF
)

// ErrProtocol is every answer that breaks the grammar; ErrTokenRefused a token the server did
// not take. Errors wrap them.
var (
	ErrProtocol     = errors.New("rmbt: protocol")
	ErrTokenRefused = errors.New("rmbt: token refused")
)

func protoErr(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrProtocol}, a...)...)
}

// Conn is one test connection after TLS: a fixed read buffer and a fixed write buffer, so no
// chunk allocates (REQ-PP-0084, REQ-RM-0025).
type Conn struct {
	c       net.Conn
	buf     []byte
	r, w    int
	scratch []byte
	off     int  // the connection's position in the upload source
	offSet  bool // off was given

	// Version is the server's protocol version from its greeting ("RMBTv<version>").
	Version string
	// ChunkDefault, ChunkMin and ChunkMax are the server's CHUNKSIZE line, inside the
	// specification's bounds.
	ChunkDefault, ChunkMin, ChunkMax int
}

// NewConn wraps an established (TLS) connection.
func NewConn(c net.Conn) *Conn {
	return &Conn{c: c, buf: make([]byte, readBuf), scratch: make([]byte, writeBuf)}
}

// Close closes the connection.
func (c *Conn) Close() error { return c.c.Close() }

// Handshake runs phase 1 on the connection: with upgrade the HTTP upgrade (server type
// RMBThttp), without it the greeting is read at once (server type RMBT); then the token, OK and
// CHUNKSIZE (specification "Communication protocol").
func (c *Conn) Handshake(upgrade bool, host, userAgent, token string) error {
	if !printableNoSpace(token) || len(token) > maxToken {
		return protoErr("token not printable or too long")
	}
	if upgrade {
		if err := c.upgrade(host, userAgent); err != nil {
			return err
		}
	}
	if err := c.greeting(upgrade); err != nil {
		return err
	}
	if err := c.expectAccept("TOKEN"); err != nil {
		return err
	}
	if err := c.writeLine("TOKEN " + token); err != nil {
		return err
	}
	line, err := c.readLine()
	if err != nil {
		return err
	}
	if string(line) != "OK" {
		return ErrTokenRefused
	}
	if line, err = c.readLine(); err != nil {
		return err
	}
	return c.chunkSize(line)
}

// upgrade sends the upgrade request in one write and reads the 101 answer (at most 8 KiB).
func (c *Conn) upgrade(host, userAgent string) error {
	if !printableNoSpace(host) || !printable(userAgent) {
		return protoErr("host or user agent not printable")
	}
	req := "GET /rmbt HTTP/1.1\r\nHost: " + host + "\r\nConnection: Upgrade\r\nUpgrade: RMBT\r\n" +
		"RMBT-Version: " + ProtocolVersion + "\r\nUser-Agent: " + userAgent + "\r\n\r\n"
	if _, err := c.c.Write([]byte(req)); err != nil {
		return err
	}
	total, upgraded := 0, false
	for i := 0; ; i++ {
		line, err := c.readLine()
		if err != nil {
			return err
		}
		total += len(line) + 2
		switch {
		case total > upgradeMax:
			return protoErr("upgrade answer too long")
		case i == 0 && !bytes.HasPrefix(line, []byte("HTTP/1.1 101")):
			return protoErr("no 101 answer to the upgrade")
		case len(line) == 0 && !upgraded:
			return protoErr("answer without Upgrade: RMBT")
		case len(line) == 0:
			return nil
		case strings.EqualFold(strings.TrimSpace(string(line)), "upgrade: rmbt"):
			upgraded = true
		}
	}
}

// greeting reads "RMBTv<version>"; NUL bytes before it are skipped after an upgrade (rmbtd.c
// sends the literal's NUL after the 101 answer).
func (c *Conn) greeting(skipNUL bool) error {
	line, err := c.readLine()
	if err != nil {
		return err
	}
	if skipNUL {
		line = bytes.TrimLeft(line, "\x00")
	}
	v, ok := bytes.CutPrefix(line, []byte("RMBTv"))
	if !ok || len(v) == 0 || len(v) > 32 || !printableNoSpace(string(v)) {
		return protoErr("no greeting")
	}
	c.Version = string(v)
	return nil
}

// chunkSize reads "CHUNKSIZE <default> [<min> <max>]" and bounds it by the specification.
func (c *Conn) chunkSize(line []byte) error {
	f := strings.Fields(string(line))
	if (len(f) != 2 && len(f) != 4) || f[0] != "CHUNKSIZE" {
		return protoErr("no CHUNKSIZE line")
	}
	n := make([]int, 0, 3)
	for _, s := range f[1:] {
		v, err := smallInt(s)
		if err != nil || v < 1 || v > MaxChunk {
			return protoErr("chunk size out of range")
		}
		n = append(n, v)
	}
	c.ChunkDefault, c.ChunkMin, c.ChunkMax = n[0], MinChunk, MaxChunk
	if len(n) == 3 {
		c.ChunkMin, c.ChunkMax = max(n[1], MinChunk), min(n[2], MaxChunk)
	}
	if c.ChunkMin > c.ChunkMax || n[0] < MinChunk {
		return protoErr("chunk sizes inconsistent")
	}
	return nil
}

// command waits for the ACCEPT line that offers name and sends the command line.
func (c *Conn) command(name, line string) error {
	if err := c.expectAccept(name); err != nil {
		return err
	}
	return c.writeLine(line)
}

// expectAccept reads an "ACCEPT ..." line that lists name.
func (c *Conn) expectAccept(name string) error {
	line, err := c.readLine()
	if err != nil {
		return err
	}
	f := strings.Fields(string(line))
	if len(f) < 2 || f[0] != "ACCEPT" {
		return protoErr("ACCEPT expected")
	}
	for _, w := range f[1:] {
		if w == name {
			return nil
		}
	}
	return protoErr("command not offered")
}

// Quit sends QUIT and reads BYE (best effort: the caller closes the connection either way).
func (c *Conn) Quit() error {
	if err := c.command("QUIT", "QUIT"); err != nil {
		return err
	}
	line, err := c.readLine()
	if err != nil {
		return err
	}
	if string(line) != "BYE" {
		return protoErr("BYE expected")
	}
	return nil
}

// readTime reads "TIME <ns>" with ns > 0.
func (c *Conn) readTime() (int64, error) {
	line, err := c.readLine()
	if err != nil {
		return 0, err
	}
	t, b, err := ParseTimeLine(line)
	if err != nil || b >= 0 {
		return 0, protoErr("TIME line expected")
	}
	return t, nil
}

// ParseTimeLine parses "TIME <t>" (bytes -1) or "TIME <t> BYTES <b>"; t > 0, b >= 0, both at
// most 19 digits.
func ParseTimeLine(line []byte) (t, b int64, err error) {
	f := strings.Fields(string(line))
	if (len(f) != 2 && len(f) != 4) || f[0] != "TIME" || (len(f) == 4 && f[2] != "BYTES") {
		return 0, 0, protoErr("not a TIME line")
	}
	if t, err = digits(f[1]); err != nil || t == 0 {
		return 0, 0, protoErr("bad time")
	}
	b = -1
	if len(f) == 4 {
		if b, err = digits(f[3]); err != nil {
			return 0, 0, protoErr("bad byte count")
		}
	}
	return t, b, nil
}

// digits parses 1-19 ASCII digits.
func digits(s string) (int64, error) {
	if len(s) == 0 || len(s) > 19 {
		return 0, protoErr("number length")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, protoErr("not a number")
		}
	}
	return strconv.ParseInt(s, 10, 64)
}

func smallInt(s string) (int, error) {
	if len(s) > 9 {
		return 0, protoErr("number too long")
	}
	v, err := digits(s)
	return int(v), err
}

func printable(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < ' ' || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

func printableNoSpace(s string) bool { return s != "" && printable(s) && !strings.Contains(s, " ") }
