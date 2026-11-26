package ipc

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sync"
)

// errTooLong is a frame that passed its read limit before its newline.
var errTooLong = errors.New("frame over the read limit")

// The frames of F-04c 3.10.1, as written.
type requestFrame struct {
	V    int             `json:"v"`
	ID   int64           `json:"id"`
	Verb string          `json:"verb"`
	Args json.RawMessage `json:"args"`
}

type answerFrame struct {
	V      int             `json:"v"`
	ID     int64           `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

type eventFrame struct {
	V     int             `json:"v"`
	ID    int64           `json:"id"`
	Event json.RawMessage `json:"event"`
}

// Marshal encodes v as the frames do (O-F04-354, C-03's half; the form of the log encoder of
// brief 3.1.1): no HTML escaping (encoding/json escapes <, > and & by default, which grows a text
// by six bytes per character), U+2028 and U+2029 written as they are (encoding/json escapes them
// for JavaScript), no newline. The size of a frame is measured after this encoding.
func Marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return lineSeparatorsAsIs(bytes.TrimSuffix(b.Bytes(), []byte("\n"))), nil
}

// lineSeparatorsAsIs turns encoding/json's escapes \u2028 and \u2029 back into the characters.
// In encoding/json's output every backslash starts an escape, so an escape is found by walking
// them in pairs (a text holding a backslash and "u2028" is "\\u2028" and stays).
func lineSeparatorsAsIs(b []byte) []byte {
	if !bytes.Contains(b, []byte(`\u202`)) {
		return b
	}
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		if b[i] != '\\' || i+1 >= len(b) {
			out = append(out, b[i])
			continue
		}
		if lit, ok := separator(string(b[i:min(i+6, len(b))])); ok {
			out = append(out, lit...)
			i += 5
			continue
		}
		out = append(out, b[i], b[i+1])
		i++
	}
	return out
}

// separator is the character of encoding/json's escape of a line separator.
func separator(esc string) (string, bool) {
	switch esc {
	case `\u2028`:
		return "\u2028", true
	case `\u2029`:
		return "\u2029", true
	}
	return "", false
}

// frame encodes one frame with its newline.
func frame(v any) ([]byte, error) {
	b, err := Marshal(v)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// rawResult encodes a handler's result; nil is the empty object.
func rawResult(v any) (json.RawMessage, error) {
	switch r := v.(type) {
	case nil:
		return json.RawMessage(`{}`), nil
	case json.RawMessage:
		return r, nil
	}
	return Marshal(v)
}

// frameReader reads frames of at most a limit each, the newline included. It never holds more
// than the limit of a frame: a frame that reaches the limit without its newline is errTooLong,
// and the reader is not used again (the connection is closed).
type frameReader struct {
	r   *bufio.Reader
	buf []byte
}

func newFrameReader(r io.Reader) *frameReader {
	return &frameReader{r: bufio.NewReaderSize(r, readBufBytes)}
}

func (fr *frameReader) next(limit int) ([]byte, error) {
	fr.buf = fr.buf[:0]
	for {
		chunk, err := fr.r.ReadSlice('\n')
		if len(fr.buf)+len(chunk) > limit {
			return nil, errTooLong
		}
		fr.buf = append(fr.buf, chunk...)
		if err == nil {
			return fr.buf, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			if errors.Is(err, io.EOF) && len(fr.buf) > 0 {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, err
		}
	}
}

// maxPooledBuf is the largest line buffer a reader keeps when it goes back to the pool: the size
// of its read buffer. A reader that took a larger frame (up to 64 KiB, config.import 1.5 MiB)
// drops it, so a burst of 32 connections with large frames leaves at most 32 x 8 KiB pooled,
// not 32 x 64 KiB (check of RT-1043b6, m1).
const maxPooledBuf = readBufBytes

// readerPool keeps the frame readers of ended connections for the next ones (RT-1043b6): a
// status call made a 4 KiB read buffer each time, about a third of what the server allocated
// for it. A pooled reader is reset onto the new connection, so no byte of an earlier one is
// read again. sync.Pool moves what it holds to a victim cache at a GC and drops it at the next,
// so an unused reader stays reachable through at most two collections.
type readerPool struct{ p sync.Pool }

func (rp *readerPool) get(r io.Reader) *frameReader {
	if fr, ok := rp.p.Get().(*frameReader); ok {
		fr.r.Reset(r)
		return fr
	}
	return newFrameReader(r)
}

func (rp *readerPool) put(fr *frameReader) {
	fr.r.Reset(nil)
	fr.buf = fr.buf[:0]
	if cap(fr.buf) > maxPooledBuf {
		fr.buf = nil
	}
	rp.p.Put(fr)
}
