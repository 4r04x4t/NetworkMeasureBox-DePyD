package lite

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Round 2, finding c (a mutation gap of round 1): two requests in one write are not both
// answered: the first answer says Connection: close and the connection ends, so a request can
// never be read out of a buffer the answer did not see (no pipelining, no request smuggling past
// a refusal).
func TestPipelinedRequestsAreNotServed(t *testing.T) {
	b := newBed(t, nil)
	c := b.dial("127.0.0.1:40010")
	br := bufio.NewReader(c)
	one := "GET /api/status HTTP/1.1\r\nHost: 127.0.0.1\r\nAccept-Encoding: gzip\r\n\r\n"
	r := send(t, c, br, one+"GET /speed HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n", false)
	if r.status != 200 || r.header["connection"] != "close" {
		t.Fatalf("first answer: %d %v", r.status, r.header)
	}
	if rest, _ := io.ReadAll(br); len(rest) != 0 {
		t.Errorf("the second request was answered: %q", rest)
	}
	// one request per write keeps the connection
	c2 := b.dial("127.0.0.1:40011")
	br2 := bufio.NewReader(c2)
	for i := range 2 {
		if r := send(t, c2, br2, one, false); r.status != 200 || r.header["connection"] == "close" {
			t.Fatalf("request %d alone: %d %v", i, r.status, r.header)
		}
	}
}

// failingListener fails its first n accepts with err, then hands out the connections of its
// pipe; entered is closed when it waits on the pipe the first time.
type failingListener struct {
	*pipeListener
	n       int
	err     error
	entered chan struct{}
}

func (l *failingListener) Accept() (net.Conn, error) {
	if l.n > 0 {
		l.n--
		return nil, l.err
	}
	if l.entered != nil {
		close(l.entered)
		l.entered = nil
	}
	return l.pipeListener.Accept()
}

// Round 2, finding b: a failed accept (EMFILE when the 64 descriptors are used up) does not end
// the server: it is counted, the server waits (longer each time, at most acceptWaitMax) and takes
// the next connection. A listener closed under it ends Serve with its error.
func TestAcceptFailureIsSurvived(t *testing.T) {
	const failures = 12
	b := newBed(t, nil)
	srv, err := New(b.srv.cfg)
	if err != nil {
		t.Fatal(err)
	}
	pl := &pipeListener{ch: make(chan net.Conn), done: make(chan struct{})}
	entered := make(chan struct{})
	ln := &failingListener{pipeListener: pl, n: failures, entered: entered,
		err: &net.OpError{Op: "accept", Net: "tcp", Err: os.NewSyscallError("accept4", syscall.EMFILE)}}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	waitFor(t, "the accepts after the failures", func() bool {
		b.clk.Advance(acceptWaitMax)
		select {
		case <-entered:
			return true
		default:
			return false
		}
	})
	if n := b.noticed(NoticeAcceptFailed); n != failures {
		t.Errorf("failures counted %d, want %d", n, failures)
	}
	client, server := net.Pipe()
	defer func() { _ = client.Close() }()
	pl.ch <- peerConn{Conn: server, remote: addr("127.0.0.1:40012")}
	r := send(t, client, bufio.NewReader(client), "GET /api/status HTTP/1.1\r\nHost: 127.0.0.1\r\nAccept-Encoding: gzip\r\nConnection: close\r\n\r\n", false)
	if r.status != 200 {
		t.Fatalf("after %d failed accepts: %d", failures, r.status)
	}
	select {
	case err := <-served:
		t.Fatalf("Serve ended: %v", err)
	default:
	}
	srv.Close()
	if err := <-served; err != nil {
		t.Errorf("Serve after Close: %v", err)
	}
	// a listener closed under the server ends Serve with its error
	srv2, _ := New(b.srv.cfg)
	closedLn := &failingListener{pipeListener: &pipeListener{ch: make(chan net.Conn), done: make(chan struct{})}, n: 1, err: fmt.Errorf("accept: %w", net.ErrClosed)}
	if err := srv2.Serve(closedLn); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Errorf("closed listener: %v", err)
	}
	srv2.Close()
}

// The wait after failed accepts doubles from acceptWaitMin and stops at acceptWaitMax.
func TestAcceptWaitIsBounded(t *testing.T) {
	if acceptWaitMin <= 0 || acceptWaitMax > 2*time.Second || acceptWaitMin > acceptWaitMax {
		t.Fatalf("wait %v..%v", acceptWaitMin, acceptWaitMax)
	}
}

// The request reader on any bytes (round 2): it never panics, and what it takes has a path of
// the allowed bytes without "..", "//" or a "." segment, at most maxQueryParams parameters and at
// most one Host header.
func FuzzReadRequest(f *testing.F) {
	for _, seed := range []string{
		"GET / HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n",
		"GET /./speed HTTP/1.1\r\nHost: a\r\nHost: b\r\n\r\n",
		"HEAD /api/speed/results?limit=5&before=9 HTTP/1.0\r\n\r\n",
		"GET /assets/app.00d55b902a07.css HTTP/1.1\r\nIf-None-Match: \"x\"\r\nAccept-Encoding: gzip;q=0\r\n\r\n",
		"GET / HTTP/1.1\r\nContent-Length: 0\r\nConnection: close\r\n\r\nGET / HTTP/1.1\r\n\r\n",
		// package RT-WEB-2: POSTs with a body, at, over and without their route's limit
		"POST /api/settings/save HTTP/1.1\r\nHost: 127.0.0.1\r\nOrigin: http://127.0.0.1\r\nContent-Length: 22\r\n\r\npassword=x&port=5201%0a",
		"POST /api/speed/run HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 1\r\n\r\nx",
		"POST /api/login HTTP/1.1\r\nContent-Length: 257\r\nContent-Length: 1\r\n\r\n",
		"POST /api/settings/reset HTTP/1.1\r\nContent-Length: 99999\r\n\r\n",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		table := routes()
		limit := func(path string) (int, bool) { e := lookup(table, path); return e.body, e.stream }
		req, err := readRequest(bufio.NewReaderSize(strings.NewReader(raw), readBuffer), limit)
		if err != nil {
			return
		}
		// package RT-WEB-2, R5: a body is taken only on a POST, and never over its route's limit;
		// RTUI2: a streamed route's body is never read into memory
		most, stream := limit(req.path)
		if len(req.body) > 0 && (!req.post || stream || len(req.body) > most || len(req.body) > maxSaveBody) {
			t.Fatalf("a body of %d bytes was taken on %q (limit %d)", len(req.body), req.path, most)
		}
		if !safePath(req.path) || strings.Contains(req.path, "..") || strings.Contains(req.path, "//") || len(req.query) > maxQueryParams {
			t.Fatalf("taken: %+v", req)
		}
		for _, seg := range strings.Split(req.path, "/") {
			if seg == "." {
				t.Fatalf("a dot segment was taken: %q", req.path)
			}
		}
		if strings.Count(strings.ToLower(raw[:min(len(raw), strings.Index(raw+"\r\n\r\n", "\r\n\r\n"))]), "\nhost:") > 1 {
			t.Fatalf("two Host headers were taken: %q", raw)
		}
	})
}
