package tg

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strconv"
)

// The HTTP/1.1 answer reader (brief 5.6): a status line and at most 32 header lines within
// 8 KiB, then a body given by Content-Length or sent chunked, at most 64 KiB either way.
// Anything else is a bad answer and the connection is closed.

const (
	maxHeadBytes   = 8 << 10
	maxHeaderLines = 32
	// MaxBodyBytes is the largest answer body read.
	MaxBodyBytes  = 64 << 10
	readerBytes   = 4 << 10
	maxChunkLine  = 64
	statusLineMin = len("HTTP/1.1 200")
)

// errAnswer is every refusal of the reader; errOffline is a connection that ended, failed or
// timed out before the answer was whole.
var (
	errAnswer  = errors.New("tg: bad answer")
	errOffline = errors.New("tg: offline")
)

// readErr tells a line too long for the reader (a bad answer) from a failed read.
func readErr(err error) error {
	if errors.Is(err, bufio.ErrBufferFull) {
		return errAnswer
	}
	return errOffline
}

// response is one answer: the status, the body, and whether the connection may be used again.
type response struct {
	status int
	body   []byte
	keep   bool
}

// head is what the header lines said.
type head struct {
	length    int // -1: none
	chunked   bool
	close     bool
	remaining int // bytes of the head budget left (the trailer of a chunked body uses it too)
}

// readResponse reads one answer from r.
func readResponse(r *bufio.Reader) (response, error) {
	h := head{length: -1, remaining: maxHeadBytes}
	line, err := h.line(r)
	if err != nil {
		return response{}, err
	}
	status, err := statusOf(line)
	if err != nil {
		return response{}, err
	}
	if err := h.headers(r); err != nil {
		return response{}, err
	}
	var body []byte
	switch {
	case h.chunked && h.length >= 0, !h.chunked && h.length < 0:
		return response{}, errAnswer
	case h.chunked:
		body, err = h.chunks(r)
	default:
		body = make([]byte, h.length)
		if _, rerr := io.ReadFull(r, body); rerr != nil {
			err = errOffline
		}
	}
	if err != nil {
		return response{}, err
	}
	return response{status: status, body: body, keep: !h.close}, nil
}

// line reads one line of the head without its line end, inside the head's budget.
func (h *head) line(r *bufio.Reader) ([]byte, error) {
	line, err := r.ReadSlice('\n')
	if err != nil {
		return nil, readErr(err)
	}
	if len(line) > h.remaining {
		return nil, errAnswer
	}
	h.remaining -= len(line)
	line = bytes.TrimSuffix(line, []byte("\n"))
	return bytes.TrimSuffix(line, []byte("\r")), nil
}

// statusOf reads "HTTP/1.x NNN ...".
func statusOf(line []byte) (int, error) {
	if len(line) < statusLineMin || (!bytes.HasPrefix(line, []byte("HTTP/1.1 ")) && !bytes.HasPrefix(line, []byte("HTTP/1.0 "))) {
		return 0, errAnswer
	}
	code := line[9:12]
	if len(line) > statusLineMin && line[statusLineMin] != ' ' {
		return 0, errAnswer
	}
	n, err := strconv.Atoi(string(code))
	if err != nil || n < 100 || n > 599 || code[0] == '+' || code[0] == '-' {
		return 0, errAnswer
	}
	return n, nil
}

// headers reads the header lines up to the empty line.
func (h *head) headers(r *bufio.Reader) error {
	for n := 0; ; n++ {
		line, err := h.line(r)
		if err != nil {
			return err
		}
		if len(line) == 0 {
			return nil
		}
		name, value, ok := bytes.Cut(line, []byte(":"))
		if n == maxHeaderLines || !ok || len(name) == 0 {
			return errAnswer
		}
		if err := h.take(string(bytes.ToLower(name)), bytes.TrimSpace(value)); err != nil {
			return err
		}
	}
}

// take notes the three headers the reader acts on.
func (h *head) take(name string, value []byte) error {
	switch name {
	case "content-length":
		n, err := strconv.Atoi(string(value))
		if err != nil || n < 0 || n > MaxBodyBytes || h.length >= 0 || len(value) == 0 || value[0] == '+' {
			return errAnswer
		}
		h.length = n
	case "transfer-encoding":
		if !bytes.EqualFold(value, []byte("chunked")) || h.chunked {
			return errAnswer
		}
		h.chunked = true
	case "connection":
		h.close = h.close || bytes.EqualFold(value, []byte("close"))
	}
	return nil
}

// chunks reads a chunked body: size lines in hex (an extension after ";" is skipped), the
// chunks, the last chunk of size 0 and the trailer lines up to the empty line.
func (h *head) chunks(r *bufio.Reader) ([]byte, error) {
	var body []byte
	for {
		line, err := r.ReadSlice('\n')
		if err != nil {
			return nil, readErr(err)
		}
		if len(line) > maxChunkLine {
			return nil, errAnswer
		}
		size, _, _ := bytes.Cut(bytes.TrimRight(line, "\r\n"), []byte(";"))
		n, err := strconv.ParseUint(string(bytes.TrimSpace(size)), 16, 31)
		if err != nil || len(body)+int(n) > MaxBodyBytes {
			return nil, errAnswer
		}
		if n == 0 {
			return body, h.trailer(r)
		}
		at := len(body)
		body = append(body, make([]byte, n)...)
		if _, err := io.ReadFull(r, body[at:]); err != nil {
			return nil, errOffline
		}
		if end, err := h.line(r); err != nil {
			return nil, err
		} else if len(end) != 0 {
			return nil, errAnswer
		}
	}
}

// trailer skips the trailer lines of a chunked body.
func (h *head) trailer(r *bufio.Reader) error {
	for {
		line, err := h.line(r)
		if err != nil {
			return err
		}
		if len(line) == 0 {
			return nil
		}
	}
}
