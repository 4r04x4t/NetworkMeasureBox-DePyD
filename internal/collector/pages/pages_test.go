//go:build !router

package pages

import (
	"bytes"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/collector/auth"
	"nmb/internal/collector/settings"
	"nmb/internal/collector/store"
	"nmb/internal/collector/wire"
	tbclock "nmb/internal/testbed/clock"
)

const (
	uid  = "nmb-abcd-efgh-jkmn"
	pass = "collector-pass-1"
	now  = int64(1_800_000_000_000)
)

const upload = `{"box_uid": "` + uid + `", "box_name": "<b>Shop</b>", "case_id": "=HYPERLINK(1)",
  "speedtests": [{"id": 1, "ts": 1799999000000, "engine": "rtr", "down_bps": 90000000, "up_bps": 20000000, "ping_us": 12000},
                 {"id": 2, "ts": 1799999100000, "engine": "ookla", "down_bps": 95000000, "server_name": "-2+3"},
                 {"id": 3, "ts": 1799999200000, "engine": "rtr", "error": "@SUM(A1)", "status": "failed"}]}`

func newHandler(t testing.TB) *Handler {
	t.Helper()
	dir := t.TempDir()
	hash, err := auth.NewHash([]byte(pass), bytes.NewReader(make([]byte, 16)))
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Update(dir, func(s *settings.Snapshot) (*settings.Snapshot, error) { return s.WithPassword(hash), nil }); err != nil {
		t.Fatal(err)
	}
	clk := tbclock.New(time.Unix(1_800_000_000, 0), time.UTC)
	hold, err := settings.NewHolder(dir, clk, nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	in, ref := wire.ParseIngest([]byte(upload), wire.Options{Limits: wire.IngestLimits(), NowMs: now})
	if ref != wire.RefNone {
		t.Fatal(ref.Code())
	}
	if _, ref, err := st.Ingest(store.Who{Token: "t1", MaxBoxes: 1, NowMs: now}, in); err != nil || ref != wire.RefNone {
		t.Fatal(err, ref.Code())
	}
	return New(Options{Store: st, Settings: hold, Gate: auth.NewGate(clk), Peer: func(*http.Request) string { return "a" },
		Now: func() time.Time { return time.UnixMilli(now) }})
}

func get(h http.Handler, target, login string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, target, nil)
	if login != "" {
		r.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("admin:"+login)))
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestPagesNeedLogin(t *testing.T) {
	h := newHandler(t)
	w := get(h, "/", "")
	if w.Code != http.StatusUnauthorized || !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Basic ") {
		t.Fatalf("no login: %d %q", w.Code, w.Header().Get("WWW-Authenticate"))
	}
	if strings.Contains(w.Body.String(), uid) {
		t.Fatal("a box shows without login")
	}
	if w := get(h, "/", "wrong-password"); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password: %d", w.Code)
	}
	w = get(h, "/", pass)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), uid) {
		t.Fatalf("right login: %d", w.Code)
	}
	for k, v := range map[string]string{"X-Frame-Options": "DENY", "Referrer-Policy": "no-referrer", "Cache-Control": "no-store"} {
		if w.Header().Get(k) != v {
			t.Errorf("%s: %q", k, w.Header().Get(k))
		}
	}
	if !strings.HasPrefix(w.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Error("no CSP")
	}
}

func TestPagesRefuseOtherMethodsAndPaths(t *testing.T) {
	h := newHandler(t)
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d", w.Code)
	}
	for _, p := range []string{"/box/../etc", "/box/NMB-ABCD", "/box/" + uid + "/x", "/api/x", "/box//" + uid,
		"/box/%6Emb-abcd-efgh-jkmn"} {
		if w := get(h, p, pass); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", p, w.Code)
		}
	}
}

func TestBoxPageEscapesAndFilters(t *testing.T) {
	h := newHandler(t)
	body := get(h, "/box/"+uid, pass).Body.String()
	if strings.Contains(body, "<b>Shop</b>") || !strings.Contains(body, "&lt;b&gt;Shop&lt;/b&gt;") {
		t.Fatal("the box name is not escaped")
	}
	if !strings.Contains(body, "<polyline class=\"down\" points=\"") || !strings.Contains(body, "90.0 Mbit/s") {
		t.Fatal("no chart or figure")
	}
	only := get(h, "/box/"+uid+"?engine=ookla", pass).Body.String()
	if !strings.Contains(only, "95.0 Mbit/s") || strings.Contains(only, "90.0 Mbit/s") {
		t.Fatal("the engine filter does not filter")
	}
	failed := get(h, "/box/"+uid+"?result=failed", pass).Body.String()
	if strings.Contains(failed, "95.0 Mbit/s") || !strings.Contains(failed, "failed") {
		t.Fatal("the result filter does not filter")
	}
	none := get(h, "/box/"+uid+"?from=2030-01-01", pass).Body.String()
	if strings.Contains(none, "Mbit/s</td>") {
		t.Fatal("the day filter does not filter")
	}
}

func TestLanguagesByQueryAndHeader(t *testing.T) {
	h := newHandler(t)
	if b := get(h, "/?lang=hu", pass).Body.String(); !strings.Contains(b, "Mérésgyűjtő") || !strings.Contains(b, `lang="hu"`) {
		t.Fatal("?lang=hu not taken")
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("admin:"+pass)))
	r.Header.Set("Accept-Language", "pt-BR,pt;q=0.8")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), `lang="pt-br"`) {
		t.Fatal("Accept-Language pt-BR not taken")
	}
	if l := pickLang("xx", "fr-CA"); l.code() != "fr" {
		t.Fatalf("fr-CA: %s", l.code())
	}
}

func TestEveryTextInElevenLanguages(t *testing.T) {
	for k := range numKeys {
		if keyNames[k] == "" {
			t.Errorf("key %d has no name", k)
		}
		en := texts[k][0]
		for i, s := range texts[k] {
			if s == "" {
				t.Errorf("%s: no %s text", keyNames[k], langs[i])
			}
			if strings.Contains(en, "{n}") != strings.Contains(s, "{n}") {
				t.Errorf("%s/%s: placeholder lost", keyNames[k], langs[i])
			}
		}
	}
}

func TestTemplatesUseKnownKeys(t *testing.T) {
	src := layout
	for _, part := range strings.Split(src, `call .T "`)[1:] {
		name, _, _ := strings.Cut(part, `"`)
		if lang(0).byName(name) == name {
			t.Errorf("template key %q unknown", name)
		}
	}
}

// TestPagesBudget is the collector's own web budget (web/budgets.json class "collector"): the
// list page with its style sheet, and every page together, gzip level 9.
func TestPagesBudget(t *testing.T) {
	h := newHandler(t)
	first := get(h, "/", pass).Body.String() + css
	whole := first + get(h, "/box/"+uid, pass).Body.String()
	b := readBudget(t)
	if n := gzipLen(first); n > b["shell_first_page"] {
		t.Errorf("first page %d B gzip, budget %d", n, b["shell_first_page"])
	}
	if n := gzipLen(whole); n > b["whole_ui"] {
		t.Errorf("whole view %d B gzip, budget %d", n, b["whole_ui"])
	}
}

func readBudget(t *testing.T) map[string]int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "web", "budgets.json"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := budgetOf(raw, "collector")
	if err != nil {
		t.Fatal(err)
	}
	return b
}
