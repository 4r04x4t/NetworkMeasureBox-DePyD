package plainhttp

import (
	"bufio"
	"errors"
	"io"
	"strconv"
)

// trailerLines bounds the trailer section of a chunked body.
const trailerLines = 64

// Body reads a response body: a fixed length, chunked, or until the connection closes. It holds
// no body bytes of its own; Read fills the caller's slice.
type Body struct {
	br      *bufio.Reader
	lim     Limits
	chunked bool
	left    int64 // bytes left in the fixed body or the current chunk; -1 = until close
	done    bool
	first   bool // no chunk read yet
}

// NewBody returns the body reader of h. A response that has no body by its status (1xx, 204,
// 304) is the caller's matter: it does not call NewBody.
func NewBody(br *bufio.Reader, h Head, lim Limits) *Body {
	b := &Body{br: br, lim: lim, chunked: h.Chunked, left: h.ContentLength, first: true}
	if h.Chunked {
		b.left = 0
	}
	if !h.Chunked && h.ContentLength == 0 {
		b.done = true
	}
	return b
}

// Read reads body bytes into p.
func (b *Body) Read(p []byte) (int, error) {
	if b.done {
		return 0, io.EOF
	}
	if b.chunked && b.left == 0 {
		if err := b.nextChunk(); err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF // closed between chunks: the last chunk never came
			}
			return 0, err
		}
		if b.done {
			return 0, io.EOF
		}
	}
	if b.left > 0 && int64(len(p)) > b.left {
		p = p[:b.left]
	}
	n, err := b.br.Read(p)
	if b.left > 0 {
		b.left -= int64(n)
		if b.left == 0 && !b.chunked {
			b.done = true
		}
	}
	if errors.Is(err, io.EOF) && (b.left > 0 || b.chunked) {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

// nextChunk ends the current chunk (CRLF) and reads the next chunk size line; a zero size reads
// the trailers and ends the body.
func (b *Body) nextChunk() error {
	if !b.first {
		// The line limit lets a stray line through to the check below, which is the one that
		// refuses it (a limit of 0 would refuse it as "too long" and leave the check dead).
		line, err := readLine(b.br, b.lim.Line)
		if err != nil {
			return err
		}
		if len(line) != 0 {
			return protoErr("no CRLF after chunk data")
		}
	}
	b.first = false
	line, err := readLine(b.br, b.lim.Line)
	if err != nil {
		return err
	}
	size, err := ParseChunkSize(line)
	if err != nil {
		return err
	}
	if size > 0 {
		b.left = size
		return nil
	}
	b.done = true
	return b.trailers()
}

func (b *Body) trailers() error {
	for range trailerLines {
		line, err := readLine(b.br, b.lim.Line)
		if err != nil {
			return err
		}
		if len(line) == 0 {
			return nil
		}
	}
	return protoErr("more than %d trailer lines", trailerLines)
}

// ParseChunkSize reads a chunk size line (RFC 9112 7.1): hex digits, then optional extensions
// after ';' (ignored). At most 8 hex digits and at most 2^31.
func ParseChunkSize(line []byte) (int64, error) {
	hex := line
	for i, c := range line {
		if c == ';' || c == ' ' || c == '\t' {
			hex = line[:i]
			break
		}
	}
	if len(hex) == 0 || len(hex) > 8 || !printable(string(line)) {
		return 0, protoErr("bad chunk size")
	}
	for _, c := range hex {
		if !isHex(c) {
			return 0, protoErr("bad chunk size")
		}
	}
	v, err := strconv.ParseInt(string(hex), 16, 64)
	if err != nil || v > maxLength {
		return 0, protoErr("chunk size out of range")
	}
	return v, nil
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}
