//go:build !router

package rtr

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/testbed/clock"
)

// testCA is a CA and a server configuration whose leaf names the fake hosts.
type testCA struct {
	pool *x509.CertPool
	srv  *tls.Config
}

func newCA(t *testing.T) testCA {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	from, to := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"},
		NotBefore: from, NotAfter: to, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "rmbt.test"},
		NotBefore: from, NotAfter: to, DNSNames: []string{"control.test", "control-b.test", "rmbt.test"},
		IPAddresses: []net.IP{net.ParseIP("192.0.2.10")},
		KeyUsage:    x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, caCert, &leafKey.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	cert := tls.Certificate{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}
	return testCA{pool: pool, srv: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}}
}

// fakeNet maps host:port to loopback listeners and records every dial.
type fakeNet struct {
	mu    sync.Mutex
	to    map[string]string
	dials []string
	fail  map[string]bool
}

func (n *fakeNet) dial(ctx context.Context, network, address string) (net.Conn, error) {
	n.mu.Lock()
	n.dials = append(n.dials, address)
	to, ok := n.to[address]
	failing := n.fail[address]
	n.mu.Unlock()
	if failing || !ok {
		return nil, fmt.Errorf("fake net: bound dial to %s failed on link test0", address)
	}
	var d net.Dialer
	return d.DialContext(ctx, network, to)
}

func (n *fakeNet) count(prefix string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	c := 0
	for _, d := range n.dials {
		if strings.HasPrefix(d, prefix) {
			c++
		}
	}
	return c
}

// listen starts a TLS listener whose connections serve runs.
func listen(t *testing.T, cfg *tls.Config, serve func(net.Conn)) string {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	t.Cleanup(func() { _ = ln.Close(); wg.Wait() })
	wg.Add(1)
	go accept(ln, &wg, func(c net.Conn) { serve(tls.Server(c, cfg)) })
	return ln.Addr().String()
}

// accept serves each connection of ln in its own goroutine until ln is closed.
func accept(ln net.Listener, wg *sync.WaitGroup, serve func(net.Conn)) {
	defer wg.Done()
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { _ = c.Close() }()
			serve(c)
		}()
	}
}

// fakeControl is RTR's control server: it records every body and answers from its script.
type fakeControl struct {
	mu         sync.Mutex
	bodies     map[string][]map[string]any
	terms      int64
	uuid       string
	params     map[string]any
	status     map[string]int
	retryAfter string
	errText    map[string]string
}

func newControl() *fakeControl {
	return &fakeControl{bodies: map[string][]map[string]any{}, terms: 231018,
		uuid: "11111111-2222-3333-4444-555555555555", status: map[string]int{}, errText: map[string]string{},
		params: map[string]any{"test_token": "faketoken_1700000000_hmac",
			"test_uuid": "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "open_test_uuid": "Offffffff-1111-2222-3333-444444444444",
			"test_server_address": "rmbt.test", "test_server_port": "443", "test_server_encryption": true,
			"test_server_type": "RMBThttp", "test_server_name": "Fake (Vienna)", "test_duration": "1",
			"test_numthreads": "3", "test_numpings": "10", "test_wait": "0", "client_remote_ip": "203.0.113.7",
			"provider": "Example ISP", "loop_uuid": "L99999999-8888-7777-6666-555555555555"}}
}

func (f *fakeControl) serve(c net.Conn) {
	br := bufio.NewReader(c)
	rq, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	body, _ := io.ReadAll(io.LimitReader(rq.Body, 1<<20))
	path := strings.TrimPrefix(rq.URL.Path, controlPath)
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	if m == nil {
		m = map[string]any{}
	}
	m["_ua"] = rq.Header.Get("User-Agent")
	m["_headers"] = strings.Join(headerNames(rq.Header), ",")
	f.mu.Lock()
	f.bodies[path] = append(f.bodies[path], m)
	status, answer := f.answer(path, m)
	retry := f.retryAfter
	f.mu.Unlock()
	head := "HTTP/1.1 " + strconv.Itoa(status) + " X\r\nContent-Type: application/json\r\nConnection: close\r\n"
	if retry != "" && (status == 429 || status == 403) {
		head += "Retry-After: " + retry + "\r\n"
	}
	_, _ = io.WriteString(c, head+"Content-Length: "+strconv.Itoa(len(answer))+"\r\n\r\n"+answer)
}

func headerNames(h http.Header) []string {
	var out []string
	for k := range h {
		out = append(out, k)
	}
	return out
}

// answer is the scripted answer of path; f.mu is held.
func (f *fakeControl) answer(path string, body map[string]any) (int, string) {
	if s := f.status[path]; s != 0 && s != 200 {
		return s, `{"error":["no"]}`
	}
	errs := "[]"
	if t := f.errText[path]; t != "" {
		errs = `["` + t + `"]`
	}
	switch path {
	case "settings":
		uuid := ""
		if body["terms_and_conditions_accepted"] == true {
			uuid = `"uuid":"U` + f.uuid + `",`
		}
		return 200, `{"settings":[{` + uuid + `"terms_and_conditions":{"version":` + strconv.FormatInt(f.terms, 10) +
			`,"url":"https://control.test/tc.html"},"urls":{"url_share":"https://share.test/share/"}}],"error":` + errs + `}`
	case "testRequest":
		b, _ := json.Marshal(f.params)
		return 200, strings.TrimSuffix(string(b), "}") + `,"error":` + errs + `}`
	}
	return 200, `{"error":` + errs + `}`
}

func (f *fakeControl) got(path string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.bodies[path]...)
}

// memState is an in-memory State.
type memState struct {
	mu    sync.Mutex
	files map[string][]byte
}

func newMem() *memState { return &memState{files: map[string][]byte{}} }

func (m *memState) Read(n string) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.files[n]
	return b, ok
}

func (m *memState) Write(n string, b []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.files[n] = append([]byte(nil), b...)
	return nil
}

func (m *memState) Remove(n string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.files, n)
	return nil
}

// newClock is the fake clock of a test.
func newClock() *clock.FakeClock {
	return clock.New(time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC), nil)
}
