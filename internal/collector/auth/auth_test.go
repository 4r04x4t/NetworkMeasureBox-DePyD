//go:build !router

package auth

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	tbclock "nmb/internal/testbed/clock"
)

// pythonHash is hashlib.pbkdf2_hmac("sha256", b"collector-pass-1", bytes(range(16)), 200000) in
// the Python server's form (function _hash_secret), made with Python 3.
const pythonHash = "pbkdf2$AAECAwQFBgcICQoLDA0ODw==$Xrl9WFqE3qYWLwzDOPKT0orEruKXObokE4QXxQg96I8="

func TestVerifyPythonHash(t *testing.T) {
	if !Verify(pythonHash, []byte("collector-pass-1")) {
		t.Fatal("the Python hash of the right password is refused")
	}
	for _, pw := range []string{"collector-pass-2", "", "collector-pass-1 "} {
		if Verify(pythonHash, []byte(pw)) {
			t.Errorf("wrong password %q accepted", pw)
		}
	}
}

func TestNewHashRoundTripAndForm(t *testing.T) {
	h, err := NewHash([]byte("collector-pass-1"), bytes.NewReader(make([]byte, 16)))
	if err != nil {
		t.Fatal(err)
	}
	if !Verify(h, []byte("collector-pass-1")) || !strings.HasPrefix(h, "pbkdf2$AAAAAAAAAAAAAAAAAAAAAA==$") {
		t.Fatalf("hash %q", h)
	}
	if _, err := NewHash([]byte("x"), bytes.NewReader(nil)); err == nil {
		t.Error("a failed random source gave a hash")
	}
}

func TestParseStoredRefusals(t *testing.T) {
	for _, s := range []string{"", "pbkdf2$AAEC", "sha1$AAECAwQFBgcICQoLDA0ODw==$Xrl9WFqE3qYWLwzDOPKT0orEruKXObokE4QXxQg96I8=",
		"pbkdf2$!!$Xrl9WFqE3qYWLwzDOPKT0orEruKXObokE4QXxQg96I8=", "pbkdf2$AAECAwQFBgcICQoLDA0ODw==$AAAA",
		"pbkdf2$$Xrl9WFqE3qYWLwzDOPKT0orEruKXObokE4QXxQg96I8=", strings.Repeat("a", 300)} {
		if _, ok := ParseStored(s); ok {
			t.Errorf("%q taken as a hash", s)
		}
		if Verify(s, []byte("collector-pass-1")) {
			t.Errorf("%q verified", s)
		}
	}
}

func TestCheckNew(t *testing.T) {
	cases := map[string]error{"short-one": ErrShort, "ten chars!": nil, "árvíztűrő1": nil,
		strings.Repeat("a", 129): ErrLong, "line\nbreak1": ErrControl, "tab\there123": ErrControl}
	for pw, want := range cases {
		if got := CheckNew([]byte(pw)); got != want {
			t.Errorf("%q: %v, want %v", pw, got, want)
		}
	}
}

func basic(user, pw string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pw))
}

func TestGateOKCachedAndPasswordChange(t *testing.T) {
	clk := tbclock.New(time.Unix(1_800_000_000, 0), time.UTC)
	g := NewGate(clk)
	h := basic("admin", "collector-pass-1")
	if r, _ := g.Check(context.Background(), "a", h, pythonHash); r != OK {
		t.Fatalf("right login: %d", r)
	}
	sum := len(g.cache)
	if r, _ := g.Check(context.Background(), "a", h, pythonHash); r != OK || len(g.cache) != sum {
		t.Fatal("the second check did not come from the cache")
	}
	other, _ := NewHash([]byte("another-pass-2"), bytes.NewReader(make([]byte, 16)))
	if r, _ := g.Check(context.Background(), "a", h, other); r != Denied {
		t.Fatalf("old password after a change: %d", r)
	}
	if r, _ := g.Check(context.Background(), "a", h, ""); r != NoPassword {
		t.Fatalf("no stored password: %d", r)
	}
}

func TestGateRefusesOtherUserAndBadHeader(t *testing.T) {
	g := NewGate(tbclock.New(time.Unix(1_800_000_000, 0), time.UTC))
	for _, h := range []string{"", "Bearer x", basic("root", "collector-pass-1"), "Basic !!!", basic("admin", ""),
		"Basic " + strings.Repeat("A", 600)} {
		if r, _ := g.Check(context.Background(), h, h, pythonHash); r != Denied {
			t.Errorf("%q: %d, want denied", h, r)
		}
	}
}

func TestGateLocksAfterFiveAndDoubles(t *testing.T) {
	clk := tbclock.New(time.Unix(1_800_000_000, 0), time.UTC)
	g := NewGate(clk)
	bad := basic("admin", "wrong")
	for i := 0; i < freeFailures; i++ {
		if r, _ := g.Check(context.Background(), "a", bad, pythonHash); r != Denied {
			t.Fatalf("try %d: %d", i, r)
		}
	}
	r, wait := g.Check(context.Background(), "a", basic("admin", "collector-pass-1"), pythonHash)
	if r != Locked || wait != firstLock {
		t.Fatalf("after five failures: %d %v", r, wait)
	}
	if r, _ := g.Check(context.Background(), "b", basic("admin", "collector-pass-1"), pythonHash); r != OK {
		t.Fatal("another address was locked too")
	}
	clk.Advance(firstLock)
	_, _ = g.Check(context.Background(), "a", bad, pythonHash)
	if _, wait := g.Check(context.Background(), "a", bad, pythonHash); wait != 2*firstLock {
		t.Fatalf("second lock %v, want doubled", wait)
	}
}

func TestGateBusyWhenSlotsTaken(t *testing.T) {
	clk := tbclock.New(time.Unix(1_800_000_000, 0), time.UTC)
	g := NewGate(clk)
	g.slots <- struct{}{}
	g.slots <- struct{}{}
	done := make(chan Result, 1)
	go func() {
		r, _ := g.Check(context.Background(), "a", basic("admin", "collector-pass-1"), pythonHash)
		done <- r
	}()
	if err := clk.BlockUntilPending(1, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	clk.Advance(slotWait)
	if r := <-done; r != Busy {
		t.Fatalf("no slot: %d, want busy", r)
	}
}

func FuzzParseStored(f *testing.F) {
	f.Add(pythonHash)
	f.Add("pbkdf2$$")
	f.Fuzz(func(t *testing.T, s string) {
		if salt, ok := ParseStored(s); ok && len(salt) == 0 {
			t.Fatal("empty salt taken")
		}
	})
}

func FuzzBasicPassword(f *testing.F) {
	f.Add(basic("admin", "x"))
	f.Add("Basic ")
	f.Fuzz(func(t *testing.T, h string) {
		if pw, ok := basicPassword(h); ok && (len(pw) == 0 || len(h) > maxHeader) {
			t.Fatal("empty or oversize login taken")
		}
	})
}
