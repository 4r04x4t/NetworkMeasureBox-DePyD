// Package redacttest holds the leak check every package's tests use (brief C-04 5.10). It is
// test code only: no product package imports it.
package redacttest

import (
	"bytes"
	"strings"
	"testing"

	"nmb/internal/redact"
)

// tokenPrefix is the fixed prefix of F-06's host.Secrets values (reserved.TokenPrefix), written
// out so that this package, which sits beside product code, does not import the test bed;
// TestTokenPrefixIsReserved fails when they differ.
const tokenPrefix = "test-token-"

// MinPart is F-04e T-SEC-1's part length: any 4 bytes of a secret's random part are a leak.
const MinPart = 4

// Leak is one finding: the needle's key, its number in the planted set and the byte offset in
// the output. It never holds the value.
type Leak struct {
	Key    string
	Number int
	Offset int
}

// Find returns the leaks of planted values in output: the whole value, or any part of minPart
// bytes or more. For a value of F-06's host.Secrets (prefix reserved.TokenPrefix) parts come from
// the random part only, never from the fixed prefix (O-F04-708). Folding kinds compare without
// ASCII case.
func Find(output []byte, planted redact.Needles, minPart int) []Leak {
	var out []Leak
	lower := bytes.ToLower(output)
	for i, n := range planted {
		hay, v := output, n.Value
		if folds(n.Kind) {
			hay, v = lower, strings.ToLower(v)
		}
		if off := leakAt(hay, v, minPart); off >= 0 {
			out = append(out, Leak{Key: n.Key, Number: i + 1, Offset: off})
		}
	}
	return out
}

func folds(k redact.Kind) bool {
	return k != redact.KindSecret && k != redact.KindChat && k != redact.KindCircuit
}

func leakAt(hay []byte, v string, minPart int) int {
	if v == "" {
		return -1
	}
	if off := bytes.Index(hay, []byte(v)); off >= 0 {
		return off
	}
	part := v
	if rest, ok := strings.CutPrefix(v, strings.ToLower(tokenPrefix)); ok {
		part = rest
	} else if rest, ok := strings.CutPrefix(v, tokenPrefix); ok {
		part = rest
	}
	if minPart <= 0 || len(part) < minPart {
		return -1
	}
	for i := 0; i+minPart <= len(part); i++ {
		if off := bytes.Index(hay, []byte(part[i:i+minPart])); off >= 0 {
			return off
		}
	}
	return -1
}

// NoLeak fails the test for every leak of a planted value in output; the message names the
// needle's key, its number and the byte offset, never the value (REQ-TS-0213, REQ-CT-0017).
func NoLeak(t testing.TB, output []byte, planted redact.Needles, minPart int) bool {
	t.Helper()
	leaks := Find(output, planted, minPart)
	for _, l := range leaks {
		t.Errorf("redacttest: needle %q (#%d) leaks at byte %d", l.Key, l.Number, l.Offset)
	}
	return len(leaks) == 0
}
