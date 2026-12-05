package wgkey

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
)

func hexKey(t *testing.T, s string) Key {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != Len {
		t.Fatal("bad vector")
	}
	return Key(b)
}

func TestMain(m *testing.M) { host.Main(m) }

// T-KEY-1: RFC 7748 6.1 (test key, RFC 7748 6.1): Alice's public key from her private key.
func TestRFC7748(t *testing.T) {
	priv := hexKey(t, "77076d0a7318a57d3c16c17251b26645df4c2f87ebc0992ab177fba51db92c2a")
	want := hexKey(t, "8520f0098930a754748b7ddcb43ef75a0dbf3a0d26381af4eba4a98eaa9b4e6a")
	if priv.Public() != want {
		t.Fatal("public key differs from the RFC")
	}
}

// T-KEY-2, T-KEY-4: generated private keys are clamped and distinct; PSKs are not clamped.
func TestGenerate(t *testing.T) {
	a, b := Generate(), Generate()
	if a == b || a[0]&7 != 0 || a[31]&128 != 0 || a[31]&64 == 0 || a.Public() == b.Public() {
		t.Fatal("not clamped or not distinct")
	}
	clamped := 0
	for range 64 {
		if p := GeneratePSK(); p[0]&7 == 0 && p[31]&0xc0 == 0x40 {
			clamped++
		}
	}
	if clamped == 64 {
		t.Fatal("PSKs look clamped")
	}
}

// T-KEY-3: only 44 characters of standard base64 for 32 bytes are read.
func TestParse(t *testing.T) {
	k := Generate()
	if got, err := Parse(k.Reveal()); err != nil || got != k {
		t.Fatal("round trip")
	}
	text := k.Reveal()
	for _, bad := range []string{"", text[:43], text + "=", strings.NewReplacer("+", "-", "/", "_").Replace(strings.Repeat("+/", 21)) + "A=",
		text[:43] + "A", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA==", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=="} {
		if _, err := Parse(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

// T-KEY-LOG: no formatting path shows the key.
func TestRedacted(t *testing.T) {
	k := Generate()
	text := k.Reveal()
	j, _ := json.Marshal(struct{ K Key }{k})
	outs := []string{fmt.Sprintf("%v %+v %#v %s %q %x", k, k, k, k, k, k), string(j), fmt.Sprint(&k), fmt.Sprintf("%v", []Key{k})}
	for _, o := range outs {
		if strings.Contains(o, text) || strings.Contains(o, hex.EncodeToString(k[:])) || !strings.Contains(o, Redacted) {
			t.Fatalf("leak or no mark: %s", o)
		}
	}
	var back Key
	if json.Unmarshal(j, &struct{ K *Key }{&back}) == nil {
		t.Fatal("a key was read from JSON")
	}
}
