//go:build !router

package fulld

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/internal/report/sign"
)

// B4: the daemon makes its export key once in its state folder (mode 0600), keeps it across
// restarts, and the key signs a file that --verify-report accepts and a changed one it refuses.
func TestExportKey(t *testing.T) {
	p := bedPlaces(t)
	dir := filepath.Join(p.StateRoot, folderName)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	k := p.exportKey()
	k.rand = bytes.NewReader(bytes.Repeat([]byte{7}, 32)) // made-up seed
	s, err := k.Signer()
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(dir, exportKeyFile))
	if err != nil || st.Mode().Perm() != 0o600 || st.Size() != 32 {
		t.Fatalf("key file: %v %v", err, st)
	}
	again := p.exportKey() // a restart reads the same key
	again.rand = bytes.NewReader(nil)
	s2, err := again.Signer()
	if err != nil || s2.Fingerprint() != s.Fingerprint() {
		t.Fatalf("second load: %v", err)
	}
}

// B4: --verify-report accepts a signed file and refuses a changed one, no file and a folder.
func TestVerifyReport(t *testing.T) {
	s, err := sign.NewSigner(bytes.Repeat([]byte{8}, 32)) // made-up seed
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	good := filepath.Join(tmp, "d.html")
	if err := os.WriteFile(good, s.Seal([]byte("<html>made-up</html>"), sign.HTML), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := VerifyReport([]string{good}, &out, &errOut); code != verifyGood || !strings.Contains(out.String(), s.Fingerprint()) {
		t.Fatalf("good: %d %q %q", code, out.String(), errOut.String())
	}
	raw, _ := os.ReadFile(good)                                                                                    // #nosec G304 -- the test's file
	if err := os.WriteFile(good, bytes.Replace(raw, []byte("made-up"), []byte("made-uq"), 1), 0o600); err != nil { // #nosec G703 -- a file of this test's own temporary folder
		t.Fatal(err)
	}
	out.Reset()
	if code := VerifyReport([]string{good}, &out, &errOut); code != verifyBad || !strings.HasPrefix(out.String(), "BAD") {
		t.Fatalf("changed: %d %q", code, out.String())
	}
	if code := VerifyReport(nil, &out, &errOut); code != verifyUsage {
		t.Fatalf("usage: %d", code)
	}
	if code := VerifyReport([]string{tmp}, &out, &errOut); code != verifyBad {
		t.Fatalf("folder: %d", code)
	}
}

// B4: an unknown user leaves the report unsigned (no key is made).
func TestExportKeyRefused(t *testing.T) {
	p := bedPlaces(t)
	p.Known = false
	if _, err := p.exportKey().Signer(); err == nil {
		t.Fatal("key made for an unknown user")
	}
	var k *exportKey
	if _, err := k.Signer(); err == nil {
		t.Fatal("nil key signs")
	}
}
