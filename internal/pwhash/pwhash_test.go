package pwhash

import (
	"bytes"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// TestPwhashKnownAnswers: PBKDF2-HMAC-SHA256 known answers (RFC 7914 section 11, checked
// against Python's hashlib.pbkdf2_hmac) (O-F04-184).
func TestPwhashKnownAnswers(t *testing.T) {
	cases := []struct {
		pw, salt string
		iter     int
		want     string
	}{
		{"passwd", "salt", 1, "55ac046e56e3089fec1691c22544b605f94185216dde0465e68b9d57c20dacbc49ca9cccf179b645991664b39d77ef317c71b845b1e30bd509112041d3a19783"},
		{"Password", "NaCl", 80000, "4ddcd8f60b98be21830cee5ef22701f9641a4418d04c0414aeff08876b34ab56a1d425a1225833549adb841b51c9b3176a272bdebba1d078478f62b397f33c8d"},
	}
	for _, c := range cases {
		got, err := derive(c.pw, []byte(c.salt), c.iter, 64)
		if err != nil || hex.EncodeToString(got) != c.want {
			t.Errorf("derive(%q, %q, %d) = %x, %v", c.pw, c.salt, c.iter, got, err)
		}
	}
}

// pythonPHC is the same derivation written by Python's hashlib (salt 00..0f, 600,000 rounds).
const pythonPHC = "$pbkdf2-sha256$i=600000$AAECAwQFBgcICQoLDA0ODw$lqWQTC4IyNpCMF28xdfPGOrSY21J9ZUmtgbyZpYoFHM"

// TestPwhashPHC: the PHC form round trip, a known hash verifies, a wrong password does not
// (O-F04-184; migrate/admin-hash).
func TestPwhashPHC(t *testing.T) {
	salt := make([]byte, 16)
	for i := range salt {
		salt[i] = byte(i)
	}
	got, err := HashWith("correct horse", salt, Iterations)
	if err != nil || got != pythonPHC {
		t.Fatalf("HashWith = %q, %v; want %q", got, err, pythonPHC)
	}
	for pw, want := range map[string]bool{"correct horse": true, "correct horsf": false, "": false} {
		ok, err := Verify(pw, pythonPHC)
		if err != nil || ok != want {
			t.Errorf("Verify(%q) = %v, %v; want %v", pw, ok, err, want)
		}
	}
	h, err := Hash("pw", bytes.NewReader(bytes.Repeat([]byte{7}, 16)))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Parse(h)
	if err != nil || p.Iterations != 600_000 || len(p.Salt) != 16 || len(p.Key) != 32 || Format(p) != h {
		t.Fatalf("round trip of %q: %+v %v", h, p, err)
	}
	if _, err := Hash("pw", bytes.NewReader(nil)); err == nil {
		t.Fatal("a failing random source gave a hash")
	}
}

// TestPwhashBounds: parameters out of bounds and malformed strings are refused before any
// derivation (O-F04-184; the bounded verify of FuzzPHC).
func TestPwhashBounds(t *testing.T) {
	s16, k32 := b64.EncodeToString(make([]byte, 16)), b64.EncodeToString(make([]byte, 32))
	bounds := []string{
		"$pbkdf2-sha256$i=99999$" + s16 + "$" + k32,
		"$pbkdf2-sha256$i=10000001$" + s16 + "$" + k32,
		"$pbkdf2-sha256$i=600000$" + b64.EncodeToString(make([]byte, 15)) + "$" + k32,
		"$pbkdf2-sha256$i=600000$" + b64.EncodeToString(make([]byte, 65)) + "$" + k32,
		"$pbkdf2-sha256$i=600000$" + s16 + "$" + b64.EncodeToString(make([]byte, 31)),
	}
	for _, s := range bounds {
		if _, err := Verify("x", s); !errors.Is(err, ErrBounds) {
			t.Errorf("Verify(%q) err %v, want ErrBounds", s, err)
		}
	}
	format := []string{
		"", "$pbkdf2-sha1$i=600000$" + s16 + "$" + k32, "pbkdf2-sha256$i=600000$" + s16 + "$" + k32,
		"$pbkdf2-sha256$i=0600000$" + s16 + "$" + k32, "$pbkdf2-sha256$i=+600000$" + s16 + "$" + k32,
		"$pbkdf2-sha256$i=999999999999$" + s16 + "$" + k32, "$pbkdf2-sha256$i=600000$" + s16 + "=$" + k32,
		"$pbkdf2-sha256$i=600000$" + s16 + "$" + k32 + "$", "$pbkdf2-sha256$i=600000$" + s16 + "$" + k32 + strings.Repeat("A", 256),
		"$pbkdf2-sha256$i=600000$AAAAAAAAAAAAAAAAAAAAAB$" + k32, // salt with non-zero padding bits
		"$pbkdf2-sha256$r=600000$" + s16 + "$" + k32, "$pbkdf2-sha256$i=$" + s16 + "$" + k32,
	}
	for _, s := range format {
		if _, err := Verify("x", s); !errors.Is(err, ErrFormat) {
			t.Errorf("Verify(%q) err %v, want ErrFormat", s, err)
		}
	}
	if _, err := HashWith("x", make([]byte, 16), 1); !errors.Is(err, ErrBounds) {
		t.Errorf("HashWith with 1 iteration: %v", err)
	}
}

// TestPwhashConstantTimeCompare: the key is compared with crypto/subtle only, never with
// bytes.Equal, == or a loop that stops early (O-F04-184).
func TestPwhashConstantTimeCompare(t *testing.T) {
	_, here, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("no caller information")
	}
	src, err := os.ReadFile(filepath.Join(filepath.Dir(here), "pwhash.go")) // #nosec G304 -- this package's source
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if !strings.Contains(s, "subtle.ConstantTimeCompare(got, p.Key) == 1") {
		t.Fatal("Verify does not compare with subtle.ConstantTimeCompare")
	}
	for _, bad := range []string{"bytes.Equal", "string(got) ==", "hmac.Equal(got"} {
		if strings.Contains(s, bad) {
			t.Fatalf("pwhash.go compares with %s", bad)
		}
	}
}

// FuzzPHC: Verify on any string never panics; a refused string costs no derivation and an
// accepted one is canonical with at most MaxIterations rounds, so the cost is bounded
// (REQ-RM-1078, O-F04-184).
func FuzzPHC(f *testing.F) {
	f.Add(pythonPHC)
	f.Add("$pbkdf2-sha256$i=10000000$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	f.Add("$pbkdf2-sha256$i=1$$")
	calls := 0
	counting := func(_ string, _ []byte, _, n int) ([]byte, error) {
		calls++
		return make([]byte, n), nil // the bound is checked here, not the work
	}
	f.Fuzz(func(t *testing.T, s string) {
		calls = 0
		ok, err := verify(counting, "pw", s)
		if ok && err != nil {
			t.Fatal("ok with an error")
		}
		if err != nil {
			if calls != 0 {
				t.Fatalf("refused %q after a derivation", s)
			}
			return
		}
		p, _ := Parse(s)
		if calls != 1 || p.Iterations > MaxIterations || Format(p) != s {
			t.Fatalf("accepted %q not in canonical bounded form", s)
		}
	})
}

// BenchmarkVerify600k measures one Verify at the default 600,000 iterations (brief 5.6: recorded
// per target for S-01).
func BenchmarkVerify600k(b *testing.B) {
	for range b.N {
		if ok, err := Verify("correct horse", pythonPHC); !ok || err != nil {
			b.Fatal(ok, err)
		}
	}
}
