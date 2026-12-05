//go:build !router

package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/internal/update"
)

// A throwaway key from a fixed made-up seed source; never the owner's key.
func TestRoundTrip(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "k")
	var out, errb bytes.Buffer
	if run([]string{"-genkey", "-key", key}, &out, &errb, bytes.NewReader(bytes.Repeat([]byte{7}, 32))) != 0 {
		t.Fatal(errb.String())
	}
	if fi, _ := os.Stat(key); fi.Mode().Perm() != 0o600 {
		t.Fatalf("key mode %v", fi.Mode())
	}
	if run([]string{"-genkey", "-key", key}, &out, &errb, bytes.NewReader(make([]byte, 32))) == 0 {
		t.Fatal("overwrote a key")
	}
	out.Reset()
	if run([]string{"-pub", "-key", key}, &out, &errb, nil) != 0 {
		t.Fatal(errb.String())
	}
	pub, _ := hex.DecodeString(strings.TrimSpace(out.String()))
	bin := filepath.Join(dir, "nmbd-amd64")
	if err := os.WriteFile(bin, []byte("made-up"), 0o600); err != nil {
		t.Fatal(err)
	}
	man := filepath.Join(dir, update.ManifestName)
	if run([]string{"-manifest", "-version", "1.0.0", "-commit", strings.Repeat("c", 40), "-date", "2026-12-04T09:00:00Z",
		"-file", "amd64=" + bin, "-out", man}, &out, &errb, nil) != 0 {
		t.Fatal(errb.String())
	}
	if run([]string{"-sign", "-key", key, "-in", man}, &out, &errb, nil) != 0 {
		t.Fatal(errb.String())
	}
	mb, _ := os.ReadFile(man)           // #nosec G304 -- a test fixture path (the test's temp folder or a repository file)
	sig, _ := os.ReadFile(man + ".sig") // #nosec G304 -- a test fixture path (the test's temp folder or a repository file)
	if _, err := update.Verify(mb, sig, []ed25519.PublicKey{pub}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(key, 0o644); err != nil { // #nosec G302 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
	if run([]string{"-sign", "-key", key, "-in", man}, &out, &errb, nil) == 0 {
		t.Fatal("signed with a key file others can read")
	}
	out.Reset()
	if run([]string{"-howto"}, &out, &errb, nil) != 0 || !strings.Contains(out.String(), "never in CI") {
		t.Fatal("howto")
	}
}
