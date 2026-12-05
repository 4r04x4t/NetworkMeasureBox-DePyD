//go:build !router

package cloudflare

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// testHost is the name the fake edge's certificate carries (never a real host).
const testHost = "speed.example"

// fakeReq is one request the fake edge read.
type fakeReq struct {
	Method string
	Target string
	Header textproto.MIMEHeader
	Body   int64
	Data   []byte // the first 1 MiB of an upload body, for the repetition check
}

// fakeEdge is a scriptable Cloudflare speed edge on loopback with the test CA: __down,
// __up, /cdn-cgi/trace and the metadata headers of brief 3.2 with reserved values.
type fakeEdge struct {
	ln       net.Listener
	tls      *tls.Config
	progress chan struct{}
	dlCap    int64 // bytes of one __down answer at most (keep-alive repeats)
	// shrink, when > 0, divides every __down length before dlCap (a line scaled down for the
	// fake clock, request lengths kept in proportion).
	shrink int64
	meta   string
	// answer, when set, replaces the default answer of a request; it returns the raw head
	// (status line and headers, without the final blank line), whether to answer at all
	// normally (false: the default is used) and whether to close.
	answer func(rq fakeReq, n int) (head string, use bool, closeConn bool)
	// cut, when set, closes a download connection after that many body bytes (a drop).
	cut func(conn, req int) int64
	// stall, when it says so, sends 64 KiB of the answer and then nothing until the client
	// closes the connection (a stalled stream).
	stall func(conn, req int) bool
	// silent, when it says so, sends nothing at all, not even the head, until the client closes
	// (the Pi's ISP edge with a 3rd and 4th connection, live 2026-12-05).
	silent func(conn, req int) bool
	// slowUp, when > 0, reads an upload body at most that many bytes per progress tick.
	mu      sync.Mutex
	reqs    []fakeReq
	conns   int
	upBytes int64
	wg      sync.WaitGroup
	done    chan struct{}
	// closeAfter answers every download with Connection: close and closes after the body.
	closeAfter bool
	peers      map[int]string // connection number -> the client's address
	lock       *lockstep
	once       sync.Once
}

// release ends every stalled answer.
func (s *fakeEdge) release() { s.once.Do(func() { close(s.done) }) }

const defaultMeta = "colo: XXA\r\ncity: Testville\r\ncountry: ZZ\r\nasn: 64500\r\nlatitude: 1.5\r\nlongitude: 2.5\r\n" +
	"postalcode: 99999\r\ntimezone: Etc/UTC\r\ncf-meta-ip: 2001:db8::7\r\ncf-ray: 0123456789abcdef-XXA\r\n" +
	"server-timing: cfSpeedEdge;dur=3, cfSpeedWorker;dur=2\r\n" +
	"server-timing: cfL4;desc=\"?proto=TCP&rtt=1234&min_rtt=1000&retrans=0&lost=0\"\r\n"

func startEdge(t *testing.T, ca testCA) *fakeEdge {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s := &fakeEdge{peers: map[int]string{}, ln: ln, tls: ca.srv, progress: make(chan struct{}, 1), dlCap: 1 << 20, meta: defaultMeta}
	s.done = make(chan struct{})
	t.Cleanup(func() { _ = ln.Close(); s.release(); s.wg.Wait() })
	return s
}

func (s *fakeEdge) start() {
	s.wg.Add(1)
	go s.accept()
}

func (s *fakeEdge) accept() {
	defer s.wg.Done()
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns++
		n := s.conns
		s.mu.Unlock()
		s.wg.Add(1)
		go s.serve(c, n)
	}
}

// sockBuf is the socket buffer size of both ends in the tests: small, so that what the edge
// moved is soon what the client moved.
const sockBuf = 32 << 10

// moved signals activity.
func (s *fakeEdge) moved(int) { s.tick() }

// exempt takes a connection out of the clock lock-step (a stall the test planted on purpose),
// by the client's address of that connection.
func (s *fakeEdge) exempt(conn int) {
	s.mu.Lock()
	a := s.peers[conn]
	s.mu.Unlock()
	if s.lock != nil {
		s.lock.exemptAddr(a)
	}
}

func (s *fakeEdge) tick() {
	select {
	case s.progress <- struct{}{}:
	default:
	}
}

func (s *fakeEdge) serve(c net.Conn, connNo int) {
	defer s.wg.Done()
	defer c.Close()
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetWriteBuffer(sockBuf)
		_ = tc.SetReadBuffer(sockBuf)
	}
	tc := tls.Server(c, s.tls)
	err := tc.Handshake()
	s.tick()
	if err != nil {
		return
	}
	s.mu.Lock()
	s.peers[connNo] = c.RemoteAddr().String()
	s.mu.Unlock()
	br, w := bufio.NewReader(tc), bufio.NewWriterSize(tc, 64<<10)
	for reqNo := 0; ; reqNo++ {
		rq, err := s.read(br, connNo)
		if err != nil {
			return
		}
		keep := s.respond(w, rq, connNo, reqNo)
		err = w.Flush()
		s.moved(connNo)
		if err != nil {
			return
		}
		if !keep {
			// orderly end: close_notify, then wait for the client to close (a close with
			// unread input would reset the connection and lose the answer's tail)
			_ = tc.CloseWrite()
			_, _ = io.Copy(io.Discard, tc)
			return
		}
	}
}

func (s *fakeEdge) read(br *bufio.Reader, connNo int) (fakeReq, error) {
	tr := textproto.NewReader(br)
	line, err := tr.ReadLine()
	if err != nil {
		return fakeReq{}, err
	}
	f := strings.Fields(line)
	if len(f) != 3 {
		return fakeReq{}, fmt.Errorf("bad request line %q", line)
	}
	h, err := tr.ReadMIMEHeader()
	if err != nil {
		return fakeReq{}, err
	}
	rq := fakeReq{Method: f[0], Target: f[1], Header: h}
	s.moved(connNo)
	if cl, err := strconv.ParseInt(h.Get("Content-Length"), 10, 64); err == nil {
		buf := make([]byte, sockBuf)
		for rq.Body < cl {
			n, err := br.Read(buf[:min(int64(len(buf)), cl-rq.Body)])
			if len(rq.Data) < 1<<20 {
				rq.Data = append(rq.Data, buf[:min(n, 1<<20-len(rq.Data))]...)
			}
			rq.Body += int64(n)
			s.mu.Lock()
			s.upBytes += int64(n)
			s.mu.Unlock()
			s.moved(connNo)
			if err != nil {
				s.record(rq)
				return rq, err
			}
		}
	}
	s.record(rq)
	return rq, nil
}

func (s *fakeEdge) record(rq fakeReq) {
	s.mu.Lock()
	s.reqs = append(s.reqs, rq)
	s.mu.Unlock()
}

func (s *fakeEdge) requests() []fakeReq {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]fakeReq(nil), s.reqs...)
}

// respond answers one request; false closes the connection.
func (s *fakeEdge) respond(w *bufio.Writer, rq fakeReq, connNo, reqNo int) bool {
	if s.answer != nil {
		if head, use, closeConn := s.answer(rq, reqNo); use {
			_, _ = w.WriteString(head + "\r\nContent-Length: 0\r\n\r\n")
			return !closeConn
		}
	}
	path, query, _ := strings.Cut(rq.Target, "?")
	switch path {
	case "/__down":
		n, _ := strconv.ParseInt(strings.TrimPrefix(query, "bytes="), 10, 64)
		if s.shrink > 0 && n > 0 {
			n = max(n/s.shrink, 1)
		}
		return s.down(w, min(n, s.dlCap), connNo, reqNo)
	case "/__up":
		_, _ = w.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
	case "/cdn-cgi/trace":
		body := "fl=1\nh=" + testHost + "\nip=192.0.2.9\nts=1\ncolo=XXB\nloc=ZZ\n"
		fmt.Fprintf(w, "HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
	default:
		_, _ = w.WriteString("HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\n\r\n")
	}
	return true
}

func (s *fakeEdge) down(w *bufio.Writer, n int64, connNo, reqNo int) bool {
	if s.silent != nil && n > 0 && s.silent(connNo, reqNo) {
		s.exempt(connNo)
		<-s.done
		return false
	}
	meta := ""
	if n == 0 {
		meta = s.meta
	}
	conn := ""
	if s.closeAfter && n > 0 {
		conn = "Connection: close\r\n"
	}
	fmt.Fprintf(w, "HTTP/1.1 200 OK\r\nContent-Type: application/octet-stream\r\n%s%sContent-Length: %d\r\n\r\n", meta, conn, n)
	if s.stall != nil && n > 0 && s.stall(connNo, reqNo) {
		s.exempt(connNo)
		_, _ = w.Write(make([]byte, 64<<10))
		_ = w.Flush()
		<-s.done
		return false
	}
	limit := int64(-1)
	if s.cut != nil {
		limit = s.cut(connNo, reqNo)
	}
	return s.body(w, n, limit, connNo)
}

// body writes n bytes of a __down answer; limit >= 0 cuts the connection after that many.
func (s *fakeEdge) body(w *bufio.Writer, n, limit int64, connNo int) bool {
	chunk := make([]byte, sockBuf)
	for sent := int64(0); sent < n; {
		k := min(int64(len(chunk)), n-sent)
		if limit >= 0 && sent+k > limit {
			_, _ = w.Write(chunk[:limit-sent])
			_ = w.Flush()
			return false
		}
		if _, err := w.Write(chunk[:k]); err != nil {
			return false
		}
		sent += k
		if w.Flush() != nil {
			return false
		}
		s.moved(connNo)
	}
	return !(s.closeAfter && n > 0)
}

func (s *fakeEdge) addr() string { return s.ln.Addr().String() }

// testCA is a CA and a TLS server config for speed.example made in the test.
type testCA struct {
	pool *x509.CertPool
	srv  *tls.Config
}

func newCA(t *testing.T) testCA {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	from := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"},
		NotBefore: from, NotAfter: to, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: testHost},
		NotBefore: from, NotAfter: to, DNSNames: []string{testHost},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, caCert, &leafKey.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	cert := tls.Certificate{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}
	return testCA{pool: pool, srv: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}}
}
