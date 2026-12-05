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

// LEFTOVERS-1 item 7: at the worker, a pin that does not match the collector's certificate is
// the state certificate_refused: nothing reaches the collector, the cursor stays, and the right
// pin then delivers.
func TestWorkerCertificateRefused(t *testing.T) {
	b := newBed(t, 2)
	b.w.d.Post = NewHTTPS(nil, "test") // a self-signed collector: only the pin can vouch for it
	b.s.Fingerprint = strings.Repeat("ab", 32)
	st := b.round(true)
	if st.State != StateCertRefused || st.Sent != 0 || st.LastTS == 0 || b.col.count() != 0 || b.cur.c.SpeedID != 0 {
		t.Fatalf("wrong pin: %+v sent to collector %d, cursor %+v", st, b.col.count(), b.cur.c)
	}
	sum := sha256.Sum256(b.col.srv.Certificate().Raw)
	b.s.Fingerprint = hex.EncodeToString(sum[:])
	if st := b.round(true); st.State != StateOK || st.Sent != 2 || b.col.count() != 1 {
		t.Fatalf("right pin: %+v", st)
	}
}

// GAPS-4 item 1: without a pin a self-signed collector is certificate_untrusted (not a silent
// "unreachable"), nothing is sent, and each refusal is one log line when the state changes.
func TestWorkerCertificateUntrustedLogged(t *testing.T) {
	b := newBed(t, 2)
	b.w.d.Post = NewHTTPS(nil, "test")
	var lines []string
	b.w.d.Log = func(state, line string) { lines = append(lines, state+"|"+line) }
	for i := 0; i < 2; i++ {
		if st := b.round(true); st.State != StateCertUntrusted || b.col.count() != 0 {
			t.Fatalf("no pin, self-signed: %+v, %d sent", st, b.col.count())
		}
	}
	b.s.Fingerprint = strings.Repeat("ab", 32)
	if st := b.round(true); st.State != StateCertRefused {
		t.Fatalf("wrong pin: %+v", st)
	}
	if len(lines) != 2 || !strings.HasPrefix(lines[0], StateCertUntrusted+"|") || !strings.HasPrefix(lines[1], StateCertRefused+"|") {
		t.Fatalf("log lines %q", lines)
	}
	for _, l := range lines {
		if strings.Contains(l, "127.0.0.1") || strings.Contains(l, token) {
			t.Fatalf("log line names the address or token: %q", l)
		}
	}
}
