//go:build !router

package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Made-up data only: throwaway keys from a fixed seed, made-up commits and binaries.

var (
	oldCommit = strings.Repeat("a", 40)
	newCommit = strings.Repeat("b", 40)
	oldTime   = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
)

func testKey(seed byte) (ed25519.PublicKey, ed25519.PrivateKey) {
	priv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
	return priv.Public().(ed25519.PublicKey), priv
}

type release struct {
	m    Manifest
	mb   []byte
	sig  []byte
	bins map[string][]byte
}

func makeRelease(t *testing.T, priv ed25519.PrivateKey, edit func(*Manifest)) release {
	t.Helper()
	bin := []byte("#!made-up nmbd " + newCommit + "\n")
	sum := sha256.Sum256(bin)
	m := Manifest{Format: 1, Version: "1.2.0", Commit: newCommit, Date: "2026-12-04T09:00:00Z",
		Files: map[string]File{"amd64": {Name: "nmbd-amd64", Size: int64(len(bin)), SHA256: hex.EncodeToString(sum[:])}}}
	if edit != nil {
		edit(&m)
	}
	mb, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return release{m: m, mb: mb, sig: ed25519.Sign(priv, mb), bins: map[string][]byte{"nmbd-amd64": bin}}
}

// fakeGet serves a release and counts every fetch.
type fakeGet struct {
	mu    sync.Mutex
	files map[string][]byte
	calls []string
}

func (g *fakeGet) Get(_ context.Context, u string, max int64, w io.Writer) error {
	g.mu.Lock()
	g.calls = append(g.calls, u)
	b, ok := g.files[strings.TrimPrefix(u, "https://example.test/")]
	g.mu.Unlock()
	if !ok {
		return errors.New("fetch: HTTP 404")
	}
	if int64(len(b)) > max {
		return ErrFileTooLong
	}
	_, err := w.Write(b)
	return err
}

func serve(r release) *fakeGet {
	f := map[string][]byte{ManifestName: r.mb, SigName: r.sig}
	for n, b := range r.bins {
		f[n] = b
	}
	return &fakeGet{files: f}
}

func stager(t *testing.T, keys []ed25519.PublicKey, g Getter) *Stager {
	return &Stager{Dir: filepath.Join(t.TempDir(), "update"), Keys: keys, Get: g, Base: "https://example.test/", Arch: "amd64",
		Installed: Installed{Commit: oldCommit, Time: oldTime}, Now: func() time.Time { return oldTime }}
}

func TestVerifyRefusals(t *testing.T) {
	pub, priv := testKey(1)
	other, _ := testKey(2)
	good := makeRelease(t, priv, nil)
	if _, err := Verify(good.mb, good.sig, []ed25519.PublicKey{other, pub}); err != nil {
		t.Fatalf("good release with the second slot: %v", err)
	}
	if _, err := Verify(good.mb, good.sig, nil); !errors.Is(err, ErrNoKey) || err.Error() != "no release key" {
		t.Fatalf("no key: %v", err)
	}
	if _, err := Verify(good.mb, good.sig, []ed25519.PublicKey{other}); !errors.Is(err, ErrSignature) {
		t.Fatalf("wrong key: %v", err)
	}
	bad := append([]byte(nil), good.sig...)
	bad[3] ^= 1
	if _, err := Verify(good.mb, bad, []ed25519.PublicKey{pub}); !errors.Is(err, ErrSignature) {
		t.Fatalf("damaged signature: %v", err)
	}
	mb := bytes.Replace(good.mb, []byte("1.2.0"), []byte("1.2.1"), 1)
	if _, err := Verify(mb, good.sig, []ed25519.PublicKey{pub}); !errors.Is(err, ErrSignature) {
		t.Fatalf("damaged manifest: %v", err)
	}
	for name, edit := range map[string]func(*Manifest){
		"format":      func(m *Manifest) { m.Format = 2 },
		"option name": func(m *Manifest) { f := m.Files["amd64"]; f.Name = "-oProxyCommand"; m.Files["amd64"] = f },
		"option ver":  func(m *Manifest) { m.Version = "--yes" },
		"path name":   func(m *Manifest) { f := m.Files["amd64"]; f.Name = "../nmbd"; m.Files["amd64"] = f },
		"oversize":    func(m *Manifest) { f := m.Files["amd64"]; f.Size = MaxBinary + 1; m.Files["amd64"] = f },
		"arch":        func(m *Manifest) { m.Files["mips"] = m.Files["amd64"] },
		"commit":      func(m *Manifest) { m.Commit = "HEAD" },
		"date":        func(m *Manifest) { m.Date = "yesterday" },
	} {
		r := makeRelease(t, priv, edit)
		if _, err := Verify(r.mb, r.sig, []ed25519.PublicKey{pub}); !errors.Is(err, ErrManifest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Verify(bytes.Repeat([]byte(" "), MaxManifest+1), good.sig, []ed25519.PublicKey{pub}); !errors.Is(err, ErrSignature) {
		t.Fatalf("oversize manifest: %v", err)
	}
}

func TestOfferOnlyNewer(t *testing.T) {
	_, priv := testKey(1)
	in := Installed{Commit: oldCommit, Time: oldTime}
	r := makeRelease(t, priv, nil)
	if _, err := Offer(r.m, in, "amd64"); err != nil {
		t.Fatal(err)
	}
	if _, err := Offer(r.m, in, "arm64"); !errors.Is(err, ErrNoArch) {
		t.Fatalf("arch: %v", err)
	}
	same := makeRelease(t, priv, func(m *Manifest) { m.Commit = oldCommit })
	if _, err := Offer(same.m, in, "amd64"); !errors.Is(err, ErrNotNewer) {
		t.Fatalf("equal commit: %v", err)
	}
	older := makeRelease(t, priv, func(m *Manifest) { m.Date = "2026-11-30T00:00:00Z" })
	if _, err := Offer(older.m, in, "amd64"); !errors.Is(err, ErrNotNewer) {
		t.Fatalf("older: %v", err)
	}
	if _, err := Offer(r.m, Installed{}, "amd64"); !errors.Is(err, ErrUnknown) {
		t.Fatalf("unknown installed: %v", err)
	}
}

func TestNoKeyNoFetch(t *testing.T) {
	_, priv := testKey(1)
	g := serve(makeRelease(t, priv, nil))
	s := stager(t, nil, g)
	if _, err := s.Check(context.Background()); err == nil || err.Error() != "no release key" {
		t.Fatalf("check: %v", err)
	}
	if _, err := s.Stage(context.Background()); err == nil || err.Error() != "no release key" {
		t.Fatalf("stage: %v", err)
	}
	if len(g.calls) != 0 {
		t.Fatalf("fetched without a key: %v", g.calls)
	}
	if st := ReadStatus(s.Dir); st.State != StateFailed || st.Error != "no release key" {
		t.Fatalf("status %+v", st)
	}
}

func TestStageWritesReadyLast(t *testing.T) {
	pub, priv := testKey(1)
	r := makeRelease(t, priv, nil)
	g := serve(r)
	s := stager(t, []ed25519.PublicKey{pub}, g)
	o, err := s.Check(context.Background())
	if err != nil || !o.Available || o.Commit != newCommit {
		t.Fatalf("check %+v %v", o, err)
	}
	if len(g.calls) != 2 {
		t.Fatalf("check fetched %v", g.calls)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, ReadyName)); !os.IsNotExist(err) {
		t.Fatal("check staged")
	}
	if _, err := s.Stage(context.Background()); err != nil {
		t.Fatal(err)
	}
	ready, _ := os.ReadFile(filepath.Join(s.Dir, ReadyName))
	if string(ready) != newCommit+" "+r.m.Files["amd64"].SHA256+"\n" {
		t.Fatalf("ready %q", ready)
	}
	if b, _ := os.ReadFile(filepath.Join(s.Dir, BinaryName)); !bytes.Equal(b, r.bins["nmbd-amd64"]) {
		t.Fatal("binary")
	}
	if st := ReadStatus(s.Dir); st.State != StateStaged {
		t.Fatalf("status %+v", st)
	}
}

func TestStageRefusesBadBinary(t *testing.T) {
	pub, priv := testKey(1)
	r := makeRelease(t, priv, nil)
	r.bins["nmbd-amd64"] = append([]byte("X"), r.bins["nmbd-amd64"][1:]...)
	s := stager(t, []ed25519.PublicKey{pub}, serve(r))
	if _, err := s.Stage(context.Background()); !errors.Is(err, ErrFileSHA) {
		t.Fatalf("damaged binary: %v", err)
	}
	for _, n := range []string{ReadyName, BinaryName} {
		if _, err := os.Stat(filepath.Join(s.Dir, n)); !os.IsNotExist(err) {
			t.Fatalf("%s left after a refused binary", n)
		}
	}
	s2 := stager(t, []ed25519.PublicKey{pub}, serve(makeRelease(t, priv, func(m *Manifest) { m.Commit = oldCommit })))
	if _, err := s2.Stage(context.Background()); !errors.Is(err, ErrNotNewer) {
		t.Fatalf("equal release staged: %v", err)
	}
}

func TestAllowedURL(t *testing.T) {
	for u, want := range map[string]bool{
		ReleaseBase + ManifestName:                true,
		"https://objects.githubusercontent.com/x": true,
		"http://github.com/x":                     false,
		"https://evil.example/x":                  false,
		"https://github.com.evil.example/x":       false,
		"https://user@github.com/x":               false,
		"https://github.com:8443/x":               false,
	} {
		pu, err := url.Parse(u)
		if err != nil || allowedURL(pu) != want {
			t.Errorf("%s: allowed %v, want %v", u, !want, want)
		}
		req := &http.Request{URL: pu}
		if err := checkRedirect(req, nil); (err == nil) != want {
			t.Errorf("redirect to %s: %v", u, err)
		}
		if !want {
			if err := NewHTTPGetter(nil).Get(context.Background(), u, 1, io.Discard); !errors.Is(err, ErrRedirect) {
				t.Errorf("fetch of %s: %v", u, err)
			}
		}
	}
}
