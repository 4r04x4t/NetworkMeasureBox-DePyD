package main

import (
	"bytes"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// query is one question as a resolver sends it: id 0x1234, RD, one question.
func query(name string, qtype byte) []byte {
	q := []byte{0x12, 0x34, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	for _, label := range strings.Split(name, ".") {
		q = append(q, byte(len(label))) // #nosec G115 -- a label of the test's own names, at most 64 bytes
		q = append(q, label...)
	}
	return append(q, 0, 0, qtype, 0, classIN)
}

// The name server: an A question for one of the two names gets the address, in any letter
// case; another type or another name gets the question back with no record; a message that is
// not one question gets nothing.
func TestAnswer(t *testing.T) {
	addr := netip.MustParseAddr("203.0.113.10")
	for _, name := range []string{listName, speedName, strings.ToUpper(speedName)} {
		a := answer(query(name, typeA), addr)
		if len(a) < 16 || a[0] != 0x12 || a[1] != 0x34 || a[2]&0x80 == 0 || a[7] != 1 || !bytes.HasSuffix(a, []byte{203, 0, 113, 10}) {
			t.Errorf("%s: answer %x", name, a)
		}
	}
	for _, q := range [][]byte{query(listName, 28), query("other.example", typeA)} {
		a := answer(q, addr)
		if a == nil || a[7] != 0 || len(a) != len(q) {
			t.Errorf("question %x: answer %x, want the question and no record", q, a)
		}
	}
	reply := query(listName, typeA)
	reply[2] |= 0x80
	for _, bad := range [][]byte{nil, {1, 2, 3}, reply, query(listName, typeA)[:20], append(query(strings.Repeat("a", 64)+".example", typeA), 0)} {
		if a := answer(bad, addr); a != nil {
			t.Errorf("message %x got the answer %x", bad, a)
		}
	}
}

func FuzzAnswer(f *testing.F) {
	f.Add(query(listName, typeA))
	f.Add([]byte{0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 63})
	addr := netip.MustParseAddr("203.0.113.10")
	f.Fuzz(func(t *testing.T, q []byte) {
		if a := answer(q, addr); a != nil && (len(a) < headerLen || len(a) > len(q)+16) {
			t.Fatalf("answer of %d bytes to a query of %d", len(a), len(q))
		}
	})
}

// The backend: the list names the speed server, garbage.php gives what was asked for within
// its bound, and the certificate is valid for both names under the made-up authority.
func TestBackend(t *testing.T) {
	h := routes()
	get := func(target string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		return w
	}
	if w := get("/servers.php"); w.Code != 200 || !strings.Contains(w.Body.String(), "https://"+speedName+"/backend") {
		t.Errorf("list: %d %s", w.Code, w.Body.String())
	}
	for target, want := range map[string]int{"/backend/garbage.php?ckSize=2": 2 * chunkSize, "/backend/garbage.php": chunkSize,
		"/backend/garbage.php?ckSize=5000": chunkSize, "/backend/empty.php": 0} {
		if w := get(target); w.Code != 200 || w.Body.Len() != want {
			t.Errorf("%s: %d, %d bytes, want %d", target, w.Code, w.Body.Len(), want)
		}
	}
	// a fixed day: the certificates are checked at a time inside their hour
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	cert, caPEM, err := makeCerts(now)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatal("the authority's PEM is not a certificate")
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{listName, speedName} {
		if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: name, CurrentTime: now.Add(time.Minute)}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUsage(t *testing.T) {
	ca := filepath.Join(t.TempDir(), "ca.pem")
	for _, args := range [][]string{nil, {"--addr", "203.0.113.10"}, {"--addr", "x", "--ca", ca}, {"--addr", "::1", "--ca", ca},
		{"--addr", "203.0.113.10", "--ca", "relative"}, {"--addr", "203.0.113.10", "--ca", ca, "extra"}} {
		var out, errOut bytes.Buffer
		if code := run(args, &out, &errOut); code != exitUsage || out.Len() != 0 {
			t.Errorf("%q: exit %d, stdout %q", args, code, out.String())
		}
	}
}
