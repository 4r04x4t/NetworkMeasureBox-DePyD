//go:build !router

package server_test

import (
	"bytes"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"nmb/internal/web/server"
)

// firstAsset is the address of a hashed file the shell names.
func firstAsset(t *testing.T, b *bed) string {
	t.Helper()
	shell := b.get("/")
	want(t, "shell", shell, 200, "")
	m := regexp.MustCompile(`/assets/[A-Za-z0-9._-]+`).Find(shell.body)
	if m == nil {
		t.Fatalf("the shell names no asset: %s", shell.body)
	}
	return string(m)
}

// REQ-RM-0055: a page address answers the shell; an address that is no page the same document
// with 404; nothing is redirected.
func TestUnknownPage404(t *testing.T) {
	b := newBed(t, nil)
	for _, page := range []string{"/", "/index.html", "/speed", "/outages"} {
		a := b.get(page)
		if a.status != 200 || !strings.HasPrefix(a.header.Get("Content-Type"), "text/html") || !bytes.Contains(a.body, []byte("<html")) {
			t.Fatalf("%s: %d %v", page, a.status, a.header)
		}
	}
	for _, page := range []string{"/nothing", "/speed/nothing", "/login.php", "/.env"} {
		a := b.get(page)
		if a.status != 404 || !bytes.Contains(a.body, []byte("<html")) || a.header.Get("Location") != "" {
			t.Fatalf("%s: %d %v", page, a.status, a.header)
		}
	}
	for _, path := range []string{"/speed/", "//speed", "/speed/../api/health", "/./speed", "/api", "/assets", "/static/x/y", "/export/a"} {
		a := b.get(path)
		if a.status != 404 || a.header.Get("Location") != "" || !bytes.Contains(a.body, []byte(`data-code="not_found"`)) {
			t.Fatalf("%s: %d %v %s", path, a.status, a.header, a.body)
		}
	}
}

// REQ-RM-0057: an address under /api/ is never a page: unknown ones are 404 as JSON.
func TestApiNeverShell(t *testing.T) {
	b := newBed(t, nil)
	for _, path := range []string{"/api/", "/api/nothing", "/api/speed", "/api/index.html", "/api/health/", "/api//health", "/api/auth/../health"} {
		for _, m := range []string{"GET", "POST"} {
			a := b.do(req{method: m, target: path})
			want(t, m+" "+path, a, 404, server.CodeNotFound)
			if !strings.HasPrefix(a.header.Get("Content-Type"), "application/json") || bytes.Contains(a.body, []byte("<html")) {
				t.Fatalf("%s: a page under /api/: %v", path, a.header)
			}
		}
	}
}

// REQ-RM-0040: hashed assets with a strong ETag, 304, a long cache life and gzip.
func TestAssetsETag304(t *testing.T) {
	b := newBed(t, nil)
	path := firstAsset(t, b)
	zipped := b.get(path, "Accept-Encoding: gzip")
	plain := b.get(path)
	want(t, "asset", zipped, 200, "")
	etag := zipped.header.Get("ETag")
	if !strings.HasPrefix(etag, `"`) || zipped.header.Get("Content-Encoding") != "gzip" ||
		zipped.header.Get("Cache-Control") != "public, max-age=31536000, immutable" || zipped.header.Get("Vary") != "Accept-Encoding" {
		t.Fatalf("asset headers: %v", zipped.header)
	}
	if plain.header.Get("Content-Encoding") != "" || !bytes.Equal(gunzipBody(t, zipped.body), plain.body) || len(plain.body) == 0 {
		t.Fatalf("the unpacked form differs: %d and %d bytes", len(plain.body), len(zipped.body))
	}
	again := b.get(path, "If-None-Match: "+etag)
	if again.status != 304 || len(again.body) != 0 || again.header.Get("ETag") != etag {
		t.Fatalf("If-None-Match: %d, %d bytes, %v", again.status, len(again.body), again.header)
	}
	if a := b.get(path, `If-None-Match: "other"`); a.status != 200 {
		t.Fatalf("another tag: %d", a.status)
	}
	if a := b.get("/assets/nothing.js"); a.status != 404 {
		t.Fatalf("unknown asset: %d", a.status)
	}
	if a := b.get("/assets/../manifest.json"); a.status != 404 {
		t.Fatalf("a path out of the list: %d", a.status)
	}
}

// The shell is checked with the server on every use (no-cache) and answered 304 when unchanged.
func TestShellETag(t *testing.T) {
	b := newBed(t, nil)
	shell := b.get("/", "Accept-Encoding: gzip")
	if a := b.get("/", "Accept-Encoding: gzip", "If-None-Match: "+shell.header.Get("ETag")); a.status != 304 || shell.header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("shell: %d, Cache-Control %q", a.status, shell.header.Get("Cache-Control"))
	}
	if a := b.get("/nothing", "If-None-Match: "+shell.header.Get("ETag")); a.status != 404 {
		t.Fatalf("a 404 page answered %d to If-None-Match", a.status)
	}
}

// KF-0392: an unknown language is refused, not turned into English.
func TestUnknownLang(t *testing.T) {
	b := newBed(t, nil)
	de, en := b.get("/?lang=de"), b.get("/?lang=en")
	if de.status != 200 || en.status != 200 || bytes.Equal(de.body, en.body) {
		t.Fatalf("known languages: %d %d, same body %v", de.status, en.status, bytes.Equal(de.body, en.body))
	}
	for _, lang := range []string{"xx", "EN", "en-GB-oxendict-x-very-long-private-use-tag", "", "de%00"} {
		a := b.get("/?lang=" + lang)
		if a.status != 400 || bytes.Equal(a.body, en.body) || !bytes.Contains(a.body, []byte("data-code=")) {
			t.Fatalf("lang %q: %d %s", lang, a.status, a.body)
		}
	}
	// a route that renders no text takes no lang at all
	want(t, "lang on health", b.get("/api/health?lang=en"), 400, server.CodeUnknownParam)
	want(t, "cache breaker", b.get("/api/health?_=123"), 200, "")
}

func refusalPaths(b *bed, s session) map[string]answer {
	far := req{target: "/api/health", local: untrusted, remote: farClient, host: "192.0.2.1"}
	return map[string]answer{
		"not_found":              b.get("/api/nothing"),
		"method_not_allowed":     b.do(req{method: "DELETE", target: "/api/health"}),
		"unauthenticated":        b.post("/api/auth/logout", ""),
		"session_expired":        b.post("/api/auth/logout", "", "Cookie: nmb_sid="+strings.Repeat("A", 43)),
		"csrf":                   b.post("/api/auth/logout", "", "Cookie: nmb_sid="+s.cookie),
		"cross_origin":           b.post("/api/auth/login", "{}", "Origin: http://evil.example"),
		"unsupported_media_type": b.post("/api/auth/login", "{}", "Content-Type: text/plain"),
		"invalid_json":           b.post("/api/auth/login", "{"),
		"not_object":             b.post("/api/auth/login", "[]"),
		"missing_field":          b.post("/api/auth/login", "{}"),
		"unknown_param":          b.get("/api/health?x=1"),
		"duplicate_param":        b.get("/api/health?_=1&_=2"),
		"host":                   b.do(req{target: "/api/health", host: "evil.example"}),
		"untrusted_network":      b.do(far),
		"payload_too_large":      b.post("/api/auth/login", strings.Repeat(" ", 70000)),
		"bad_credentials":        b.post("/api/auth/login", `{"username":"admin","password":"wrong password"}`),
	}
}

// KF-0285: a refusal is never HTTP 200; every refusal path answers the one error body with
// code, key and detail, and the status of the code's row in F-04e 4.8.
func TestErrorBodyShape(t *testing.T) {
	b := newBed(t, nil)
	s := b.signIn()
	b.clk.Advance(time.Second)
	for code, a := range refusalPaths(b, s) {
		e := a.errorOf(t)
		if e.Code != code || e.Key != "api.error."+code || e.Detail == "" || a.status != server.StatusOf(code) || a.status < 400 {
			t.Errorf("%s: status %d, error %+v", code, a.status, e)
		}
		if !strings.HasPrefix(a.header.Get("Content-Type"), "application/json") || a.header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: headers %v", code, a.header)
		}
		if bytes.Contains(a.body, []byte(s.cookie)) || bytes.Contains(a.body, []byte(s.csrf)) {
			t.Errorf("%s: the refusal carries the cookie or the token", code)
		}
	}
	if got := server.StatusOf("a code nobody defined"); got != 500 {
		t.Fatalf("unknown code: %d", got)
	}
}

// Brief section 6: nothing the server tells the daemon (its only output besides answers) is
// more than a kind out of a fixed list; the password, the cookie and the token cannot be in it.
func TestNoSecretInLogs(t *testing.T) {
	b := newBed(t, nil, server.Route{ID: "test.panic", Method: "GET", Pattern: "/api/test/panic", Role: server.RoleAnyone,
		Rate: server.RateRead, Handler: func(*server.Request) server.Answer { panic("secret detail " + password) }})
	s := b.signIn()
	refusalPaths(b, s)
	a := b.get("/api/test/panic")
	want(t, "a handler that panics", a, 500, server.CodeInternal)
	if bytes.Contains(a.body, []byte("secret detail")) {
		t.Fatalf("the panic's text is in the answer: %s", a.body)
	}
	want(t, "the server lives on", b.get("/api/health"), 200, "")
	kinds := 0
	b.notices.Range(func(kind, _ any) bool {
		kinds++
		if k := kind.(string); k != server.NoticePanic && k != server.NoticeOverloaded {
			t.Errorf("notice %q is not a kind of the list", k)
		}
		return true
	})
	if kinds != 1 || b.noticed(server.NoticePanic) != 1 {
		t.Fatalf("%d kinds, %d panics", kinds, b.noticed(server.NoticePanic))
	}
	credentialRefusals(t)
}

// credentialRefusals (S-01h section 5): every refusal of sys.credentials, with the test password
// as the current and the new one; the bed's cleanup fails when any refusal carries it, and the
// server notices nothing.
func credentialRefusals(t *testing.T) {
	d := defaultBed(t, nil)
	s := d.signInDefault()
	for _, body := range []string{credBody(password, "root", password), credBody(password, "admin", password),
		credBody(password, "admin", "admin"), credBody(password, "admin", password+"\\u0001"), credBody(password, "admin", newPassword),
		credBody("admin", "admin", password+password+password+password+password+password+password)} {
		if a := d.changePassword(s, body); a.status < 400 {
			t.Fatalf("not refused: %s", body)
		}
	}
	root := newBed(t, nil)
	rs := root.signIn()
	want(t, "managed", root.changePassword(rs, credBody(password, "admin", newPassword)), 409, server.CodeCredentialsManaged)
	d.notices.Range(func(kind, _ any) bool { t.Errorf("notice %v", kind); return true })
}

// F-04e 4.11: reads 20 a second with a burst of 40 per session or address, actions 2 a second
// with a burst of 5, public requests 60 a minute per address; over it 429 with Retry-After.
func TestRateLimits(t *testing.T) {
	b, e := roleBed(t, nil)
	b.public.Store(true)
	s := b.signIn()
	for i := range 41 {
		a := b.get("/api/health")
		if (i < 40) != (a.status == 200) {
			t.Fatalf("read %d from one address: %d", i, a.status)
		}
	}
	a := b.get("/api/health")
	want(t, "read over the burst", a, 429, server.CodeRateLimited)
	if a.header.Get("Retry-After") != "1" || a.errorOf(t).RetryAfterS != 1 {
		t.Fatalf("Retry-After %q", a.header.Get("Retry-After"))
	}
	want(t, "another address is not limited", b.do(req{target: "/api/health", remote: "127.0.0.2:9"}), 200, "")
	want(t, "a session has its own count", b.get("/api/health", s.headers()...), 200, "")
	b.clk.Advance(50 * time.Millisecond)
	want(t, "one read is back after 50 ms", b.get("/api/health"), 200, "")
	for i := range 6 {
		a := b.post("/api/test/lang", "{}", s.headers()...)
		if (i < 5) != (a.status == 200) {
			t.Fatalf("action %d: %d", i, a.status)
		}
	}
	for i := range 61 {
		a := b.do(req{target: "/api/test/results", remote: "127.0.0.3:9"})
		if (i < 60) != (a.status == 200) {
			t.Fatalf("public read %d: %d", i, a.status)
		}
	}
	if e.runs.Load() != 65 {
		t.Fatalf("runs %d, want 65", e.runs.Load())
	}
}

// KF-0273, KF-0278 (F-04e 4.11): a public route asked with a session counts in the read
// table of that session, not in the public table.
func TestRatePublicWithSession(t *testing.T) {
	b, e := roleBed(t, nil)
	b.public.Store(true)
	s := b.signIn()
	for i := range 40 {
		if a := b.get("/api/health", s.headers()...); a.status != 200 {
			t.Fatalf("session read %d: %d", i, a.status)
		}
	}
	want(t, "public route with a spent session read count", b.get("/api/test/results", s.headers()...), 429, server.CodeRateLimited)
	want(t, "the same route without the session", b.get("/api/test/results"), 200, "")
	if e.runs.Load() != 1 {
		t.Fatalf("runs %d, want 1", e.runs.Load())
	}
}

// Python is wrong (server.py 99-121: a dict without bound): at most 4,096 keys are kept, the
// one used longest ago is dropped.
func TestRateTableBounded(t *testing.T) {
	table := server.NewReadTable()
	addr := func(i int) netip.Addr { return netip.MustParseAddr("2001:db8::" + strconv.FormatInt(int64(i), 16)) }
	for i := range server.MaxRateKeys + 500 {
		if ok, _ := table.Take(addr(i+1), time.Duration(i)*time.Millisecond); !ok {
			t.Fatalf("first request of address %d refused", i)
		}
	}
	if table.Size() != server.MaxRateKeys {
		t.Fatalf("%d keys kept, want %d", table.Size(), server.MaxRateKeys)
	}
	// the newest address is still counted: its burst is used up after 39 more
	now := time.Duration(server.MaxRateKeys+500) * time.Millisecond
	last := addr(server.MaxRateKeys + 500)
	for i := range 40 {
		if ok, _ := table.Take(last, now); ok != (i < 39) {
			t.Fatalf("request %d of the newest address: %v", i, ok)
		}
	}
}

// SETWEB slice 7: the owner's [web] language is the pages' default; a lang parameter still
// comes first, and the browser's Accept-Language decides only when the owner chose none.
func TestOwnerLanguage(t *testing.T) {
	own := "de"
	b := newBed(t, func(c *server.Config) { c.Language = func() string { return own } })
	de, en := b.get("/?lang=de"), b.get("/?lang=en")
	if a := b.get("/", "Accept-Language: fr"); !bytes.Equal(a.body, de.body) {
		t.Fatal("the owner's language did not win over Accept-Language")
	}
	if a := b.get("/?lang=en"); !bytes.Equal(a.body, en.body) {
		t.Fatal("the lang parameter did not come first")
	}
	own = ""
	fr := b.get("/?lang=fr")
	if a := b.get("/", "Accept-Language: fr"); !bytes.Equal(a.body, fr.body) {
		t.Fatal("Accept-Language not used without the owner's choice")
	}
}
