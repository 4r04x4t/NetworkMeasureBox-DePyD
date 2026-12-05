//go:build !router

package gui_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"strings"
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/web/gui"
	"nmb/internal/web/lite"
	"nmb/internal/web/login"
	"nmb/internal/web/server"
)

func TestMain(m *testing.M) { host.Main(m) }

var langs = []string{"en", "hu", "de", "fr", "uk", "es", "it", "pt", "pt_br", "ro", "zh"}

func gunzip(t *testing.T, b []byte) string {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// U01-1-R03 (REQ-RM-0015, T-U01-01): the set is in the binary; every language has its shell, the
// page addresses match exactly (no trailing slash, no case folding, no parent of a sub-page).
func TestEmbeddedSet(t *testing.T) {
	u, err := gui.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range langs {
		doc := gunzip(t, u.Shell(l).Gzip)
		if !strings.Contains(doc, `<html lang="`+strings.ReplaceAll(l, "_", "-")[:2]) {
			t.Errorf("%s: shell has no lang attribute of its language", l)
		}
		if u.Lang(l, "") != l {
			t.Errorf("%s: not a built-in language", l)
		}
	}
	for _, p := range []string{"/", "/speed", "/speed/settings", "/outages"} {
		if !u.Page(p) {
			t.Errorf("%s is not a page", p)
		}
	}
	for _, p := range []string{"/speed/", "/Speed", "/settings", "/speed//", "//evil.example/", "/speed/../outages", "/%2fspeed"} {
		if u.Page(p) {
			t.Errorf("%s is a page", p)
		}
	}
}

type noAuth struct{}

func (noAuth) Check(string) bool { return false }
func (noAuth) Login(netip.Addr, []byte) lite.LoginAnswer {
	return lite.LoginAnswer{Result: lite.LoginFailed}
}
func (noAuth) Logout(string) {}
func (noAuth) Confirm(netip.Addr, string, []byte) lite.LoginAnswer {
	return lite.LoginAnswer{Result: lite.LoginFailed}
}
func (noAuth) Left(string) (time.Duration, bool) { return 0, false }

// The general login's methods (package S-01h), fail closed: no default, no must-change, no change.
func (noAuth) LoginFrom(netip.Addr, []byte, bool) lite.LoginAnswer {
	return lite.LoginAnswer{Result: lite.LoginFailed}
}
func (noAuth) MustChange(string) bool { return false }
func (noAuth) Source() login.Source   { return login.SourceRefused }
func (noAuth) Change(netip.Addr, string, []byte, []byte, bool) login.ChangeAnswer {
	return login.ChangeAnswer{}
}

func general(t *testing.T) *server.Server {
	t.Helper()
	u, err := gui.Load()
	if err != nil {
		t.Fatal(err)
	}
	s, err := server.New(server.Config{Clock: fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil), UI: u, Auth: noAuth{},
		Health: func() string { return server.HealthOK }, Getuid: func() int { return 1000 }})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func get(s *server.Server, path, accept string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.Host = "127.0.0.1:8080"
	r.RemoteAddr = "127.0.0.1:40000"
	r.Header.Set("Accept-Encoding", accept)
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8080}))
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

var assetRef = regexp.MustCompile(`(?:href|src)="([^"]+)"`)

// U01-1-R04 (REQ-RM-0041, -0046, -0053, -0055; T-U01-34 through S-01g's handler): the general server
// answers every page address with the shell under the strict CSP, an unknown or slash-ended address
// with 404 and no Location, and every file the shell names from its own origin, immutable.
func TestServedByGeneralServer(t *testing.T) {
	s := general(t)
	for _, p := range []string{"/", "/speed", "/speed/settings", "/outages", "/?lang=zh"} {
		w := get(s, p, "gzip")
		if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
			t.Fatalf("%s: %d %s", p, w.Code, w.Header().Get("Content-Type"))
		}
		if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe") {
			t.Errorf("%s: CSP %q", p, csp)
		}
	}
	for _, p := range []string{"/speed/", "//evil.example/", "/%2f%2fevil.example/", "/speed//", "/settings"} {
		w := get(s, p, "gzip")
		if w.Code != http.StatusNotFound || w.Header().Get("Location") != "" {
			t.Errorf("%s: %d, Location %q; want 404 without Location", p, w.Code, w.Header().Get("Location"))
		}
	}
	checkShellAssets(t, s)
}

// checkShellAssets: every file the shell names is of its own origin, and its assets are served
// immutable.
func checkShellAssets(t *testing.T, s *server.Server) {
	t.Helper()
	w := get(s, "/", "")
	doc := w.Body.String()
	if w.Header().Get("Content-Encoding") == "gzip" {
		doc = gunzip(t, w.Body.Bytes())
	}
	refs := assetRef.FindAllStringSubmatch(doc, -1)
	if len(refs) < 3 {
		t.Fatalf("the shell names %d files", len(refs))
	}
	for _, m := range refs {
		ref := m[1]
		sameOrigin := strings.HasPrefix(ref, "/") && !strings.HasPrefix(ref, "//") || strings.HasPrefix(ref, "?lang=")
		if !sameOrigin || strings.Contains(ref, ":") {
			t.Errorf("the shell names %q, not of its own origin", ref)
			continue
		}
		if !strings.HasPrefix(ref, "/assets/") {
			continue
		}
		a := get(s, ref, "gzip")
		if a.Code != http.StatusOK || !strings.Contains(a.Header().Get("Cache-Control"), "immutable") {
			t.Errorf("%s: %d %q", ref, a.Code, a.Header().Get("Cache-Control"))
		}
	}
}
