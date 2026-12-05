package sign

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func signer(t *testing.T, b byte) *Signer {
	t.Helper()
	s, err := NewSigner(bytes.Repeat([]byte{b}, 32)) // made-up test seed
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// B4: a sealed file checks good in both forms and names the key's fingerprint.
func TestSealVerify(t *testing.T) {
	s := signer(t, 1)
	for _, c := range []struct {
		k    Kind
		body string
		pre  string
	}{{HTML, "<!DOCTYPE html><p>x</p></html>", "<!-- nmb-signature v1 "}, {CSV, "a,b\n1,2\n", "#nmb-signature v1 "}} {
		out := s.Seal([]byte(c.body), c.k)
		last := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
		if !strings.HasPrefix(last[len(last)-1], c.pre) {
			t.Fatalf("trailer %q", last[len(last)-1])
		}
		r, err := Verify(out, nil)
		if err != nil || r.Fingerprint != s.Fingerprint() || !strings.HasPrefix(r.Fingerprint, "SHA256:") {
			t.Fatalf("verify: %v %q", err, r.Fingerprint)
		}
	}
}

// B4: any change of a byte, a removed trailer or another key's trailer is refused.
func TestTamper(t *testing.T) {
	s := signer(t, 2)
	out := s.Seal([]byte("a,b\n1,2\n"), CSV)
	bad := bytes.Replace(out, []byte("1,2"), []byte("1,3"), 1)
	if _, err := Verify(bad, nil); !errors.Is(err, ErrMismatch) {
		t.Fatalf("changed byte: %v", err)
	}
	if _, err := Verify([]byte("a,b\n1,2\n"), nil); !errors.Is(err, ErrNoSignature) {
		t.Fatalf("unsigned: %v", err)
	}
	other := signer(t, 3)
	swapped := append([]byte("a,b\n1,3\n"), other.Line([]byte("a,b\n1,2\n"), CSV)...)
	if _, err := Verify(swapped, nil); !errors.Is(err, ErrMismatch) {
		t.Fatalf("other body: %v", err)
	}
	if _, err := Verify([]byte("x\n#nmb-signature v1 AAA BBB\n"), nil); !errors.Is(err, ErrBadFormat) {
		t.Fatalf("bad line: %v", err)
	}
}

// B4: a detached signature line over the whole file.
func TestDetached(t *testing.T) {
	s := signer(t, 4)
	file := []byte("<html></html>")
	sig := []byte(s.Line(file, HTML) + "\n")
	if _, err := Verify(file, sig); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(append(file, ' '), sig); !errors.Is(err, ErrMismatch) {
		t.Fatalf("changed: %v", err)
	}
}

func TestBadSeed(t *testing.T) {
	if _, err := NewSigner(make([]byte, 31)); err == nil {
		t.Fatal("short seed taken")
	}
}

func FuzzVerify(f *testing.F) {
	s, _ := NewSigner(bytes.Repeat([]byte{5}, 32))
	f.Add(s.Seal([]byte("a\n"), CSV), []byte(nil))
	f.Add([]byte("x"), []byte("<!-- nmb-signature v1 a b -->"))
	f.Fuzz(func(t *testing.T, file, sig []byte) {
		_, _ = Verify(file, sig)
	})
}
