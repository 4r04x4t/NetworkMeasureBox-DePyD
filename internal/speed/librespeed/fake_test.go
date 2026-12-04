//go:build !router

package librespeed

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
	"math/big"
	"net"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeReq is one request the fake backend read.
type fakeReq struct {
	Method string
	Target string
	Header textproto.MIMEHeader
	Body   int64
}

// handler answers one request on w; it returns false to close the connection.
type handler func(w *bufio.Writer, rq fakeReq) bool

// fakeSrv is a scriptable LibreSpeed backend on loopback, plain or TLS.
type fakeSrv struct {
	ln        net.Listener
	tls       *tls.Config
	handle    handler
	dlBytes   int
	progress  chan struct{}
	quietOver int64 // a body longer than this is read without ticks (a 413 server drains it)
	mu        sync.Mutex
	reqs      []fakeReq
	conns     int
	wg        sync.WaitGroup
}

func startFake(t *testing.T, tlsCfg *tls.Config) *fakeSrv {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s := &fakeSrv{ln: ln, tls: tlsCfg, dlBytes: 256 << 10, progress: make(chan struct{}, 1)}
	s.handle = s.backend
	t.Cleanup(func() { _ = ln.Close(); s.wg.Wait() })
	return s
}

// start accepts connections. Tests set handle, dlBytes and progress before it: the goroutine
// start orders those writes before every read.
func (s *fakeSrv) start() {
	s.wg.Add(1)
	go s.accept()
}

func (s *fakeSrv) accept() {
	defer s.wg.Done()
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns++
		s.mu.Unlock()
		s.wg.Add(1)
		go s.serve(c)
	}
}

func (s *fakeSrv) tick() {
	select {
	case s.progress <- struct{}{}:
	default:
	}
}

func (s *fakeSrv) serve(c net.Conn) {
	defer s.wg.Done()
	defer c.Close()
	if s.tls != nil {
		tc := tls.Server(c, s.tls)
		err := tc.Handshake()
		s.tick()
		if err != nil {
			return
		}
		c = tc
	}
	br := bufio.NewReader(c)
	w := bufio.NewWriter(c)
	for {
		rq, err := s.read(br)
		if err != nil {
			return
		}
		keep := s.handle(w, rq)
		err = w.Flush()
		s.tick()
		if err != nil || !keep {
			return
		}
	}
}

func (s *fakeSrv) read(br *bufio.Reader) (fakeReq, error) {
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
	s.record(rq) // recorded at its head: an upload is cut at the window's end
	if cl, err := strconv.ParseInt(h.Get("Content-Length"), 10, 64); err == nil {
		buf := make([]byte, 64<<10)
		for rq.Body < cl {
			n, err := br.Read(buf[:min(int64(len(buf)), cl-rq.Body)])
			rq.Body += int64(n)
			if s.quietOver == 0 || cl <= s.quietOver {
				s.tick()
			}
			if err != nil {
				return rq, err
			}
		}
	}
	return rq, nil
}

func (s *fakeSrv) record(rq fakeReq) {
	s.mu.Lock()
	s.reqs = append(s.reqs, rq)
	s.mu.Unlock()
}

func (s *fakeSrv) requests() []fakeReq {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]fakeReq(nil), s.reqs...)
}

func (s *fakeSrv) connCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conns
}

// backend is the LibreSpeed backend: chunked garbage, empty answers, getIP JSON; any other path
// is 404 (and a test checks none came).
func (s *fakeSrv) backend(w *bufio.Writer, rq fakeReq) bool {
	path, _, _ := strings.Cut(rq.Target, "?")
	switch {
	case strings.HasSuffix(path, "/garbage.php"):
		s.chunked(w, s.dlBytes)
	case strings.HasSuffix(path, "/empty.php"):
		_, _ = w.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
	case strings.HasSuffix(path, "/getIP.php"):
		body := `{"processedString":"192.0.2.7 - Example ISP","rawIspInfo":""}`
		fmt.Fprintf(w, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
	default:
		_, _ = w.WriteString("HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\n\r\n")
	}
	return true
}

// chunked writes total bytes (endless when total < 0) in 64 KiB chunks.
func (s *fakeSrv) chunked(w *bufio.Writer, total int) {
	_, _ = w.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/octet-stream\r\nTransfer-Encoding: chunked\r\n\r\n")
	chunk := make([]byte, 64<<10)
	for left := total; left != 0; {
		n := len(chunk)
		if left > 0 {
			n = min(n, left)
			left -= n
		}
		fmt.Fprintf(w, "%x\r\n", n)
		_, _ = w.Write(chunk[:n])
		_, _ = w.WriteString("\r\n")
		if w.Flush() != nil {
			return
		}
		s.tick()
	}
	_, _ = w.WriteString("0\r\n\r\n")
}

func (s *fakeSrv) addr() string { return s.ln.Addr().String() }

// fakeNet is the engine's dialer: host:port to a fake server's address, with a fake-clock delay
// per address, a count of dials, each dial's fake time and the most dials that waited at once.
type fakeNet struct {
	mu      sync.Mutex
	to      map[string]string
	delay   map[string]time.Duration
	dials   map[string]int
	times   map[string][]time.Time
	waiting int
	maxWait int
	sleep   func(context.Context, time.Duration) error
	now     func() time.Time
}

func newNet() *fakeNet {
	return &fakeNet{to: map[string]string{}, delay: map[string]time.Duration{}, dials: map[string]int{},
		times: map[string][]time.Time{}}
}

func (n *fakeNet) dial(ctx context.Context, network, address string) (net.Conn, error) {
	n.mu.Lock()
	n.dials[address]++
	if n.now != nil {
		n.times[address] = append(n.times[address], n.now())
	}
	to, ok := n.to[address]
	d := n.delay[address]
	if n.dials[address] > 2 { // a delay holds the first two dials only (the probe's two connects)
		d = 0
	}
	n.mu.Unlock()
	if d > 0 {
		if err := n.wait(ctx, d); err != nil {
			return nil, err
		}
	}
	if !ok {
		return nil, fmt.Errorf("fake net: no route to %s", address)
	}
	var dl net.Dialer
	return dl.DialContext(ctx, network, to)
}

// wait is a dial's connect delay, counted in waiting and maxWait.
func (n *fakeNet) wait(ctx context.Context, d time.Duration) error {
	n.mu.Lock()
	n.waiting++
	n.maxWait = max(n.maxWait, n.waiting)
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		n.waiting--
		n.mu.Unlock()
	}()
	return n.sleep(ctx, d)
}

// dialTimes is the fake time of each dial of address, in dial order.
func (n *fakeNet) dialTimes(address string) []time.Time {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]time.Time(nil), n.times[address]...)
}

// dialed is how many addresses were dialed and the most dials that waited at once.
func (n *fakeNet) dialed() (addresses, maxWait int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.dials), n.maxWait
}

func (n *fakeNet) count(address string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.dials[address]
}

// testCA is a CA and a TLS server config for *.example made in the test.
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
		NotBefore: from, NotAfter: to, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "speed.example"},
		NotBefore: from, NotAfter: to, DNSNames: []string{"*.example", "speed.example"},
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
