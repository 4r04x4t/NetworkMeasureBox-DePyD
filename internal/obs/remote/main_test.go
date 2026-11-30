package remote

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"net"
	"net/netip"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"

	obslog "nmb/internal/obs/log"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/reserved"
	"nmb/internal/testbed/tier"
)

func TestMain(m *testing.M) { host.Main(m) }

func start() time.Time { return time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC) }

// receiver is the syslog receiver the brief asks this package to add in F-06's fake form (6.3):
// TCP with octet counting, optionally TLS with the test's CA; UDP datagrams (the cut of a
// connection is the writer's side, cutDialer). It listens on loopback only.
type receiver struct {
	t      testing.TB
	ln     net.Listener
	pc     net.PacketConn
	mu     sync.Mutex
	msgs   [][]byte   // every message in the order the readers added them
	byConn [][][]byte // the messages of each TCP connection, in accept order
	ended  []bool     // a connection's reader has read to its end
	conns  int
}

func newTCPReceiver(t testing.TB, cfg *tls.Config) *receiver {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if cfg != nil {
		ln = tls.NewListener(ln, cfg)
	}
	r := &receiver{t: t, ln: ln}
	go r.accept()
	t.Cleanup(func() { _ = ln.Close() })
	return r
}

// endedAny: a connection's reader has read to its end (for TLS: also a failed handshake).
func (r *receiver) endedAny() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.ended {
		if e {
			return true
		}
	}
	return false
}

func newUDPReceiver(t testing.TB) *receiver {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &receiver{t: t, pc: pc}
	go func() {
		buf := make([]byte, 65536)
		for {
			n, _, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			r.add(append([]byte(nil), buf[:n]...))
		}
	}()
	t.Cleanup(func() { _ = pc.Close() })
	return r
}

func (r *receiver) addr() string {
	if r.pc != nil {
		return r.pc.LocalAddr().String()
	}
	return r.ln.Addr().String()
}

func (r *receiver) accept() {
	for {
		c, err := r.ln.Accept()
		if err != nil {
			return
		}
		r.mu.Lock()
		i := r.conns
		r.conns++
		r.byConn, r.ended = append(r.byConn, nil), append(r.ended, false)
		r.mu.Unlock()
		go r.read(c, i)
	}
}

// read reads octet-counted frames: MSG-LEN SP MSG, of connection i. Each connection has its own
// reader, so in msgs the messages of two connections interleave; byConn keeps each one's order.
func (r *receiver) read(c net.Conn, i int) {
	defer func() {
		_ = c.Close()
		r.mu.Lock()
		r.ended[i] = true
		r.mu.Unlock()
	}()
	br := bufio.NewReader(c)
	for {
		lenText, err := br.ReadString(' ')
		if err != nil {
			return
		}
		n, err := strconv.Atoi(lenText[:len(lenText)-1])
		if err != nil || n < 1 || n > 1<<20 {
			r.t.Errorf("bad frame length %q", lenText)
			return
		}
		msg := make([]byte, n)
		if _, err := io.ReadFull(br, msg); err != nil {
			return
		}
		r.add(msg)
		r.mu.Lock()
		r.byConn[i] = append(r.byConn[i], msg)
		r.mu.Unlock()
	}
}

// perConn returns the messages of each connection and whether its reader has ended.
func (r *receiver) perConn() ([][][]byte, []bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([][][]byte, len(r.byConn))
	for i, m := range r.byConn {
		out[i] = append([][]byte(nil), m...)
	}
	return out, append([]bool(nil), r.ended...)
}

// add records a message.
func (r *receiver) add(m []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.msgs = append(r.msgs, m)
}

func (r *receiver) all() [][]byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([][]byte(nil), r.msgs...)
}

// mapDialer dials the receiver whatever the target's host is (a reserved name or address in the
// target, loopback on the wire).
type mapDialer struct{ addr string }

func (d mapDialer) DialContext(ctx context.Context, network, _ string) (net.Conn, error) {
	var nd net.Dialer
	return nd.DialContext(ctx, network, d.addr)
}

// failDialer never connects: the target is down.
type failDialer struct{}

func (failDialer) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, &net.OpError{Op: "dial", Err: errRefused{}}
}

type errRefused struct{}

func (errRefused) Error() string { return "connection refused" }

// testCA is the test's own CA and a leaf for the receiver, valid around the fake clock's time.
func testCA(t testing.TB, dns []string, ips []netip.Addr) (*x509.CertPool, *tls.Config) {
	t.Helper()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	caTmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"},
		NotBefore: start().Add(-time.Hour), NotAfter: start().Add(24 * time.Hour), IsCA: true,
		KeyUsage: x509.KeyUsageCertSign, BasicConstraintsValid: true}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := x509.ParseCertificate(caDER)
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "syslog"},
		NotBefore: start().Add(-time.Hour), NotAfter: start().Add(24 * time.Hour), DNSNames: dns,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	for _, ip := range ips {
		leaf.IPAddresses = append(leaf.IPAddresses, ip.AsSlice())
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, Time: start,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	return pool, cfg
}

// line is a log line as the core hands it to the sink.
func line(level obslog.Level, comp, event, body string, pid int) obslog.RemoteLine {
	ts := "2026-11-12T10:00:00.123Z"
	l := `{"time":"` + ts + `","level":"` + level.String() + `","comp":"` + comp + `","event":"` + event + `","msg":"` + body +
		`","boot":"0000abcd","mono":1,"pid":` + strconv.Itoa(pid) + `,"seq":1}` + "\n"
	return obslog.RemoteLine{Line: []byte(l), Level: level, Comp: comp, Event: event, Time: []byte(ts), PID: pid}
}

func waitFor(t *testing.T, ctx context.Context, what string, cond func() bool) {
	t.Helper()
	for !cond() {
		select {
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v", what, ctx.Err())
		default:
			runtime.Gosched()
		}
	}
}

func testCtx(t *testing.T) context.Context { return tier.RealDeadline(t, 60*time.Second) }

func newClock() *fake.FakeClock { return fake.New(start(), nil) }

func confirmAll(Target) bool { return true }

func reservedHost() string { return reserved.Host("syslog") }
