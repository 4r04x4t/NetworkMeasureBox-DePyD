//go:build !router

package client

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

// TestPinnedCertificate: a self-signed collector is taken only under its own fingerprint; a
// wrong pin or a broken one refuses before anything is sent, and never turns the check off.
func TestPinnedCertificate(t *testing.T) {
	col := newCollector(t)
	sum := sha256.Sum256(col.srv.Certificate().Raw)
	good := hex.EncodeToString(sum[:])
	post := NewHTTPS(nil, "t")
	url := col.srv.URL + "/api/ingest"
	if a, err := post(context.Background(), url, token, good, []byte("{}")); err != nil || a.Status != 200 {
		t.Fatalf("right pin: %v %d", err, a.Status)
	}
	bad := strings.Repeat("0", 64)
	for _, pin := range []string{bad, "zz", good[:63]} {
		if _, err := post(context.Background(), url, token, pin, []byte("{}")); !errors.Is(err, ErrPin) {
			t.Errorf("pin %q: %v, want ErrPin", pin, err)
		}
	}
	if col.count() != 1 {
		t.Fatalf("%d bodies reached the collector, want only the pinned one", col.count())
	}
}

func TestFingerprintRule(t *testing.T) {
	sum := sha256.Sum256([]byte("x"))
	h := hex.EncodeToString(sum[:])
	var colons []string
	for i := 0; i < 64; i += 2 {
		colons = append(colons, strings.ToUpper(h[i:i+2]))
	}
	withColons := strings.Join(colons, ":")
	for _, ok := range []string{h, strings.ToUpper(h), withColons} {
		if !ValidFingerprint(ok) || NormalFingerprint(ok) != h {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"", h[:62], h + "00", "g" + h[1:], ":" + h, strings.Replace(withColons, ":", "", 1) + "0"} {
		if ValidFingerprint(bad) {
			t.Errorf("%q taken", bad)
		}
	}
	s := Apply(Defaults(), map[string]string{"url": "https://c.example", "token": token, "fingerprint": "nope"})
	if s.Ready() {
		t.Fatal("a broken pin left the upload ready (it must stop it, never drop the check)")
	}
	if s = Apply(s, map[string]string{"fingerprint": withColons}); !s.Ready() {
		t.Fatal("a valid pin is not ready")
	}
}

func FuzzFingerprint(f *testing.F) {
	f.Add("AB:CD")
	f.Fuzz(func(t *testing.T, s string) {
		if ValidFingerprint(s) && len(NormalFingerprint(s)) != 64 {
			t.Fatalf("%q taken", s)
		}
	})
}
