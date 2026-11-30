// Package plainhttp is a small HTTP/1.1 client over a given connection for the speed engines
// (brief M-17 section 5, RT-SPD-2 4.2): it writes one request, reads a bounded response head and
// gives the body as a reader over a caller's buffer. It never follows a redirect, never holds a
// body, and has no TLS of its own: the caller wraps the connection (or not, on the router).
package plainhttp

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Limits bound a response head (brief M-17 3.7).
type Limits struct {
	StatusLine int // bytes of the status line
	Line       int // bytes of one header line
	Lines      int // header lines
	Total      int // bytes of the whole head
}

// DefaultLimits returns the brief's bounds: 256 B status line, 2,048 B per line, 64 lines, 8 KiB.
func DefaultLimits() Limits { return Limits{StatusLine: 256, Line: 2048, Lines: 64, Total: 8 << 10} }

// ReaderSize is the bufio.Reader size a caller must use: larger than every line bound.
const ReaderSize = 4 << 10

// ErrProtocol is every refused response form; errors wrap it.
var ErrProtocol = errors.New("plainhttp: protocol error")

// maxLength bounds a Content-Length and a chunk size (2^31, safe on 32-bit).
const maxLength = 1 << 31

// Head is the part of a response head an engine uses.
type Head struct {
	Status        int
	ContentLength int64 // -1 when absent
	Chunked       bool
	Close         bool   // Connection: close
	Location      string // raw, bounded by Limits.Line
	RetryAfter    int64  // seconds; -1 when absent or not a number of seconds
}

func protoErr(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrProtocol}, a...)...)
}

// readLine reads one CRLF (or LF) ended line of at most limit bytes (the ending not counted).
func readLine(br *bufio.Reader, limit int) ([]byte, error) {
	b, err := br.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) || len(b) > limit+2 {
		return nil, protoErr("line longer than %d", limit)
	}
	if err != nil {
		return nil, err
	}
	b = bytes.TrimSuffix(b[:len(b)-1], []byte{'\r'})
	if len(b) > limit {
		return nil, protoErr("line longer than %d", limit)
	}
	return b, nil
}

// ReadHead reads a response head within lim.
func ReadHead(br *bufio.Reader, lim Limits) (Head, error) {
	line, err := readLine(br, lim.StatusLine)
	if err != nil {
		return Head{}, err
	}
	h := Head{ContentLength: -1, RetryAfter: -1}
	if h.Status, err = parseStatus(line); err != nil {
		return Head{}, err
	}
	total := len(line)
	for n := 0; ; n++ {
		if n > lim.Lines {
			return Head{}, protoErr("more than %d header lines", lim.Lines)
		}
		line, err = readLine(br, lim.Line)
		if err != nil {
			return Head{}, err
		}
		if total += len(line) + 2; total > lim.Total {
			return Head{}, protoErr("head longer than %d", lim.Total)
		}
		if len(line) == 0 {
			break
		}
		if err := h.field(line); err != nil {
			return Head{}, err
		}
	}
	if h.Chunked && h.ContentLength >= 0 {
		return Head{}, protoErr("both Content-Length and chunked")
	}
	return h, nil
}

// parseStatus reads "HTTP/1.x NNN reason".
func parseStatus(line []byte) (int, error) {
	s := string(line)
	if !strings.HasPrefix(s, "HTTP/1.1 ") && !strings.HasPrefix(s, "HTTP/1.0 ") {
		return 0, protoErr("bad status line")
	}
	code := s[len("HTTP/1.1 "):]
	if len(code) < 3 || (len(code) > 3 && code[3] != ' ') {
		return 0, protoErr("bad status code")
	}
	for _, c := range []byte(code[:3]) {
		if c < '0' || c > '9' {
			return 0, protoErr("bad status code")
		}
	}
	v, _ := strconv.Atoi(code[:3]) // three digits: never fails
	if v < 100 {
		return 0, protoErr("bad status code")
	}
	return v, nil
}

// field reads one header field into h.
func (h *Head) field(line []byte) error {
	if line[0] == ' ' || line[0] == '\t' {
		return protoErr("obsolete line folding")
	}
	name, value, ok := strings.Cut(string(line), ":")
	if !ok || name == "" || strings.ContainsAny(name, " \t") || !printable(value) {
		return protoErr("bad header field")
	}
	return h.set(strings.ToLower(name), strings.Trim(value, " \t"))
}

// set keeps one known field.
func (h *Head) set(name, value string) error {
	switch name {
	case "content-length":
		return h.setLength(value)
	case "transfer-encoding":
		if !strings.EqualFold(value, "chunked") || h.Chunked {
			return protoErr("transfer coding not allowed")
		}
		h.Chunked = true
	case "content-encoding":
		if !strings.EqualFold(value, "identity") {
			return protoErr("content coding not allowed")
		}
	case "connection":
		h.Close = h.Close || strings.EqualFold(value, "close")
	case "location":
		h.Location = value
	case "retry-after":
		h.RetryAfter = parseSeconds(value)
	}
	return nil
}

func parseSeconds(value string) int64 {
	if value == "" || value[0] < '0' || value[0] > '9' {
		return -1
	}
	v, err := strconv.ParseInt(value, 10, 32)
	if err != nil {
		return -1
	}
	return v
}

func (h *Head) setLength(value string) error {
	if value == "" || value[0] < '0' || value[0] > '9' {
		return protoErr("bad Content-Length")
	}
	v, err := strconv.ParseInt(value, 10, 64)
	if err != nil || v > maxLength {
		return protoErr("bad Content-Length")
	}
	if h.ContentLength >= 0 && h.ContentLength != v {
		return protoErr("two Content-Lengths")
	}
	h.ContentLength = v
	return nil
}

// printable says whether s holds only visible ASCII, space, tab or bytes >= 0x80 (obs-text).
func printable(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 0x20 && c != '\t') || c == 0x7f {
			return false
		}
	}
	return true
}
