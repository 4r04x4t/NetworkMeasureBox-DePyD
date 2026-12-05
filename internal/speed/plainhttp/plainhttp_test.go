package plainhttp

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func reader(s string) *bufio.Reader { return bufio.NewReaderSize(strings.NewReader(s), ReaderSize) }

// M17-R19: huge heads and smuggling forms are refused.
func TestHugeHeadersRefused(t *testing.T) {
	long := "HTTP/1.1 200 OK\r\nX: " + strings.Repeat("a", 2050) + "\r\n\r\n"
	many := "HTTP/1.1 200 OK\r\n" + strings.Repeat("X: y\r\n", 70) + "\r\n"
	total := "HTTP/1.1 200 OK\r\n" + strings.Repeat("X: "+strings.Repeat("b", 1000)+"\r\n", 10) + "\r\n"
	status := "HTTP/1.1 200 " + strings.Repeat("c", 300) + "\r\n\r\n"
	endless := "HTTP/1.1 200 OK\r\nX: " + strings.Repeat("d", 10000)
	for name, in := range map[string]string{"line": long, "lines": many, "total": total, "status": status, "endless": endless} {
		if _, err := ReadHead(reader(in), DefaultLimits()); !errors.Is(err, ErrProtocol) {
			t.Errorf("%s: err %v, want protocol error", name, err)
		}
	}
}

// M17-R19: Content-Length with chunked, two lengths, other codings, folding.
func TestLengthAndChunkedRefused(t *testing.T) {
	for _, in := range []string{
		"HTTP/1.1 200 OK\r\nContent-Length: 5\r\nTransfer-Encoding: chunked\r\n\r\n",
		"HTTP/1.1 200 OK\r\nContent-Length: 5\r\nContent-Length: 6\r\n\r\n",
		"HTTP/1.1 200 OK\r\nContent-Length: +5\r\n\r\n",
		"HTTP/1.1 200 OK\r\nTransfer-Encoding: gzip, chunked\r\n\r\n",
		"HTTP/1.1 200 OK\r\nContent-Encoding: gzip\r\n\r\n",
		"HTTP/1.1 200 OK\r\nX: a\r\n b\r\n\r\n",
		"HTTP/1.1 200 OK\r\nBad Name: a\r\n\r\n",
		"HTTP/2 200\r\n\r\n",
		"HTTP/1.1 2x0 OK\r\n\r\n",
	} {
		if _, err := ReadHead(reader(in), DefaultLimits()); !errors.Is(err, ErrProtocol) {
			t.Errorf("%q: err %v", in, err)
		}
	}
	h, err := ReadHead(reader("HTTP/1.1 503 x\r\nRetry-After: 120\r\nLocation: https://speed.example/\r\nConnection: close\r\nContent-Length: 0\r\n\r\n"), DefaultLimits())
	if err != nil || h.Status != 503 || h.RetryAfter != 120 || h.Location != "https://speed.example/" || !h.Close || h.ContentLength != 0 {
		t.Fatalf("head %+v %v", h, err)
	}
}

// M17-R20: chunk sizes are strict.
func TestChunkedVectors(t *testing.T) {
	good := map[string]int64{"0": 0, "ec0": 0xec0, "100000": 0x100000, "A;ext=1": 10, "80000000": 1 << 31}
	for in, want := range good {
		if v, err := ParseChunkSize([]byte(in)); err != nil || v != want {
			t.Errorf("%q: %d %v", in, v, err)
		}
	}
	for _, in := range []string{"", "-1", "0x10", "123456789", "80000001", "g", "+1", " 1", "1\x00"} {
		if _, err := ParseChunkSize([]byte(in)); !errors.Is(err, ErrProtocol) {
			t.Errorf("%q accepted", in)
		}
	}
	body := "4\r\nabcd\r\n2;x\r\nef\r\n0\r\nT: 1\r\n\r\n"
	got, err := io.ReadAll(NewBody(reader(body), Head{Chunked: true, ContentLength: -1}, DefaultLimits()))
	if err != nil || string(got) != "abcdef" {
		t.Fatalf("got %q %v", got, err)
	}
	// Chunk data not followed by CRLF (RFC 9112 7.1): refused even when a valid last chunk follows.
	for _, in := range []string{"4\r\nabcdXX\r\n0\r\n\r\n", "4\r\nabcdX\r\n0\r\n\r\n", "4\r\nabcd0\r\n\r\n"} {
		got, err := io.ReadAll(NewBody(reader(in), Head{Chunked: true, ContentLength: -1}, DefaultLimits()))
		if !errors.Is(err, ErrProtocol) || !strings.Contains(err.Error(), "no CRLF after chunk data") {
			t.Fatalf("missing CRLF %q: %q %v", in, got, err)
		}
	}
	// Cut short: inside a chunk, before the next size line, inside the size line, in the trailers.
	for _, in := range []string{"4\r\nab", "4\r\nabcd\r\n", "", "0", "4\r\nabcd\r\n0\r\nX: y\r\n"} {
		_, err = io.ReadAll(NewBody(reader(in), Head{Chunked: true, ContentLength: -1}, DefaultLimits()))
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("short body %q: %v", in, err)
		}
	}
}

func TestFixedBody(t *testing.T) {
	br := reader("hello world")
	got, err := io.ReadAll(NewBody(br, Head{ContentLength: 5}, DefaultLimits()))
	if err != nil || string(got) != "hello" {
		t.Fatalf("%q %v", got, err)
	}
	rest, _ := io.ReadAll(br)
	if string(rest) != " world" {
		t.Fatalf("body read past its length: %q", rest)
	}
}

// M17-R26: the request bytes, and no CR/LF injection.
func TestRequestBytesGolden(t *testing.T) {
	var b bytes.Buffer
	err := WriteRequest(&b, Request{Method: "POST", Host: "speed.example", Target: "/empty.php?r=1",
		UserAgent: "NetworkMeasureBox/1", ContentLength: 20, ContentType: "application/octet-stream"})
	want := "POST /empty.php?r=1 HTTP/1.1\r\nHost: speed.example\r\nUser-Agent: NetworkMeasureBox/1\r\n" +
		"Accept: */*\r\nAccept-Encoding: identity\r\nConnection: keep-alive\r\n" +
		"Content-Type: application/octet-stream\r\nContent-Length: 20\r\n\r\n"
	if err != nil || b.String() != want {
		t.Fatalf("got %q %v", b.String(), err)
	}
	b.Reset() // the page headers are written only when set, and checked like every field
	err = WriteRequest(&b, Request{Method: "GET", Host: "h", Target: "/", UserAgent: "u", Referer: "https://h/", Origin: "https://h"})
	if err != nil || !strings.Contains(b.String(), "Referer: https://h/\r\nOrigin: https://h\r\n") {
		t.Fatalf("page headers %q %v", b.String(), err)
	}
	for _, r := range []Request{
		{Method: "GET", Host: "speed.example", Target: "/", UserAgent: "u", Referer: "a\r\nEvil: 1"},
		{Method: "GET", Host: "speed.example", Target: "/", UserAgent: "u", Origin: "a b"},
		{Method: "GET", Host: "speed.example", Target: "/x\r\nEvil: 1", UserAgent: "u"},
		{Method: "GET", Host: "a b", Target: "/", UserAgent: "u"},
		{Method: "GET", Host: "speed.example", Target: "x", UserAgent: "u"},
		{Method: "GET", Host: "speed.example", Target: "/", UserAgent: "u\r\n"},
		{Method: "DELETE", Host: "speed.example", Target: "/", UserAgent: "u"},
	} {
		if err := WriteRequest(io.Discard, r); !errors.Is(err, ErrProtocol) {
			t.Errorf("%+v accepted", r)
		}
	}
}

func FuzzReadHead(f *testing.F) {
	f.Add([]byte("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n"))
	f.Add([]byte("HTTP/1.0 301 x\r\nLocation: http://speed.example\r\nContent-Length: 3\r\n\r\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		h, err := ReadHead(bufio.NewReaderSize(bytes.NewReader(b), ReaderSize), DefaultLimits())
		if err != nil {
			return
		}
		if h.Status < 100 || h.Status > 999 || (h.Chunked && h.ContentLength >= 0) || h.ContentLength > maxLength {
			t.Fatalf("accepted bad head %+v", h)
		}
		if len(h.Location) > DefaultLimits().Line {
			t.Fatal("location over the line bound")
		}
	})
}

func FuzzChunked(f *testing.F) {
	f.Add([]byte("4\r\nabcd\r\n0\r\n\r\n"))
	f.Add([]byte("ffffffff\r\n"))
	f.Add([]byte("4\r\nabcdXX\r\n0\r\n\r\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		got, err := io.ReadAll(NewBody(bufio.NewReaderSize(bytes.NewReader(b), ReaderSize),
			Head{Chunked: true, ContentLength: -1}, DefaultLimits()))
		if err == nil && len(got) > len(b) {
			t.Fatalf("body %d longer than input %d", len(got), len(b))
		}
		if want, ok := framed(b); err == nil && (!ok || !bytes.Equal(got, want)) {
			t.Fatalf("accepted %q as %q; strict framing: %q %v", b, got, want, ok)
		}
	})
}

// framed is an independent decoder of the chunk framing (RFC 9112 7.1, 2.2) for FuzzChunked:
// size lines (hex before ';', space or tab), data, then an empty line; a zero size, then trailer
// lines to an empty one. Lines end in LF with an optional CR before it.
func framed(b []byte) ([]byte, bool) {
	var out []byte
	for {
		line, rest, ok := cutLine(b)
		hex := line
		if i := bytes.IndexAny(line, "; \t"); i >= 0 {
			hex = line[:i]
		}
		n, err := strconv.ParseInt(string(hex), 16, 64)
		if !ok || err != nil || n < 0 || n > int64(len(rest)) {
			return nil, false
		}
		if n == 0 {
			return out, trailersEnd(rest)
		}
		end, after, ok := cutLine(rest[n:])
		if !ok || len(end) != 0 {
			return nil, false
		}
		out, b = append(out, rest[:n]...), after
	}
}

func cutLine(b []byte) (line, rest []byte, ok bool) {
	line, rest, ok = bytes.Cut(b, []byte("\n"))
	return bytes.TrimSuffix(line, []byte("\r")), rest, ok
}

func trailersEnd(b []byte) bool {
	for {
		line, rest, ok := cutLine(b)
		if !ok || len(line) == 0 {
			return ok
		}
		b = rest
	}
}
