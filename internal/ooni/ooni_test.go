//go:build !router

package ooni

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConsentRoundTrip(t *testing.T) {
	at := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	for _, up := range []bool{false, true} {
		c, err := ParseConsent(MarshalConsent(Consent{SummaryVersion: SummaryVersion, At: at, Upload: up}))
		if err != nil || !c.Valid() || c.Upload != up || !c.At.Equal(at) {
			t.Fatalf("%v %+v", err, c)
		}
	}
}

func TestConsentRefusals(t *testing.T) {
	for _, b := range []string{"", "{}", `{"risks":false,"summary_version":1,"at_utc":"2026-12-04T10:00:00Z"}`,
		`{"risks":true,"summary_version":0,"at_utc":"2026-12-04T10:00:00Z"}`,
		`{"risks":true,"summary_version":1,"at_utc":"yesterday"}`,
		`{"risks":true,"summary_version":1,"at_utc":"2026-12-04T10:00:00Z","x":1}`,
		`{"risks":true,"summary_version":1,"at_utc":"2026-12-04T10:00:00Z"}{}`,
		strings.Repeat(" ", consentMax+1)} {
		if _, err := ParseConsent([]byte(b)); err == nil {
			t.Errorf("accepted %q", b)
		}
	}
	if (Consent{SummaryVersion: SummaryVersion + 1, At: time.Unix(1, 0)}).Valid() {
		t.Error("another summary's consent is valid")
	}
}

func TestAssetFor(t *testing.T) {
	for _, c := range [][2]string{{"amd64", ""}, {"arm64", ""}, {"arm", "7"}, {"arm", "6"}, {"386", ""}} {
		a, ok := AssetFor(c[0], c[1])
		if !ok || len(a.SHA256) != 64 || !strings.HasPrefix(a.URL(), releaseBase) {
			t.Errorf("%v: %+v", c, a)
		}
	}
	for _, c := range [][2]string{{"mips", ""}, {"mipsle", ""}, {"arm", "5"}, {"riscv64", ""}} {
		if _, ok := AssetFor(c[0], c[1]); ok {
			t.Errorf("%v has a program", c)
		}
	}
}

func served(t *testing.T, body []byte, status int) Getter {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return func(ctx context.Context, _ string) (*http.Response, error) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
		return srv.Client().Do(req)
	}
}

func asset(body []byte) Asset {
	s := sha256.Sum256(body)
	return Asset{Name: "miniooni-test", SHA256: hex.EncodeToString(s[:])}
}

func TestFetchPinned(t *testing.T) {
	body := []byte("\x7fELF pinned program")
	dir := t.TempDir()
	if err := Fetch(context.Background(), served(t, body, 200), dir, asset(body)); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, ProgramName)
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm() != 0o500 || Verify(p, asset(body)) != nil {
		t.Fatalf("%v %v", err, fi)
	}
	// Already there: no second download (a failing getter is not called).
	fail := func(context.Context, string) (*http.Response, error) { t.Fatal("downloaded again"); return nil, nil }
	if err := Fetch(context.Background(), fail, dir, asset(body)); err != nil {
		t.Fatal(err)
	}
}

func TestFetchRefusals(t *testing.T) {
	body := []byte("the pinned program")
	cases := map[string]Getter{
		"wrong hash": served(t, []byte("another program"), 200),
		"status":     served(t, body, 404),
	}
	for name, g := range cases {
		dir := t.TempDir()
		if err := Fetch(context.Background(), g, dir, asset(body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if left, _ := os.ReadDir(dir); len(left) != 0 {
			t.Errorf("%s: left %v", name, left)
		}
	}
	if ok, err := copyHashed(&bytes.Buffer{}, bytes.NewReader(make([]byte, 11)), asset(make([]byte, 11)).SHA256, 10); ok || err == nil {
		t.Error("over the bound accepted")
	}
}

func TestVerifyRefusals(t *testing.T) {
	body := []byte("program")
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	_ = os.WriteFile(p, []byte("changed"), 0o600)
	if Verify(p, asset(body)) == nil {
		t.Error("a changed program verified")
	}
	_ = os.WriteFile(p, body, 0o600)
	l := filepath.Join(dir, "link")
	_ = os.Symlink(p, l)
	if Verify(l, asset(body)) == nil {
		t.Error("a link verified")
	}
	if Verify(dir, asset(body)) == nil {
		t.Error("a folder verified")
	}
}
