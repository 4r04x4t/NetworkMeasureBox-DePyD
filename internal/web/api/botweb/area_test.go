//go:build !router

package botweb_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"nmb/internal/botact"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/websrv"
	area "nmb/internal/web/api/botweb"
	"nmb/internal/web/server"
)

func TestMain(m *testing.M) { host.Main(m) }

const (
	password   = "correct horse battery"
	hashRounds = 10000
	tok        = "123456789:AAEhBP0av28bQ2Y8C1z0c3QF9WLyP6n2Gjk"
)

type bed struct {
	t        *testing.T
	clk      *fake.FakeClock
	srv      *server.Server
	status   *botact.Status
	noHelp   bool
	wrote    []string
	staged   string
	unstaged int
	stageErr error
	conf     []string
	audits   []string
	events   []string
	cookie   string
	csrf     string
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC), nil)}
	b.srv = websrv.General(t, b.clk, password, hashRounds)
	a, err := area.New(area.Deps{
		Status: func() (botact.Status, error) {
			if b.status == nil {
				return botact.Status{}, os.ErrNotExist
			}
			return *b.status, nil
		},
		Result: func() (botact.Result, error) { return botact.Result{}, os.ErrNotExist },
		Helper: func() bool { return !b.noHelp },
		Write:  func(p []byte) error { b.wrote = append(b.wrote, string(p)); return nil },
		Stage: func(p []byte) error {
			if b.stageErr != nil {
				return b.stageErr
			}
			b.staged = string(p)
			return nil
		},
		Unstage: func() { b.unstaged++ },
		Conf: func(l, n, s string) error {
			b.conf = append(b.conf, l+"|"+n+"|"+s)
			return nil
		},
		Random: func(p []byte) error {
			for i := range p {
				p[i] = 0xab
			}
			return nil
		},
		Now:   b.clk.Wall,
		Audit: func(e string, _ []string) { b.audits = append(b.audits, e) },
		Event: func(k string) { b.events = append(b.events, k) }})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Register(b.srv); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *bed) signIn() {
	a := b.do("POST", "/api/auth/login", `{"username":"admin","password":"`+password+`"}`, true)
	if a.Code != 200 {
		b.t.Fatalf("login: %d %s", a.Code, a.Body)
	}
	var s struct {
		CSRF string `json:"csrf"`
	}
	_ = json.Unmarshal(a.Body.Bytes(), &s)
	b.csrf = s.CSRF
	b.cookie, _, _ = strings.Cut(strings.TrimPrefix(a.Header().Get("Set-Cookie"), server.CookieName+"="), ";")
}

func (b *bed) do(method, target, body string, withCSRF bool) *httptest.ResponseRecorder {
	b.clk.Advance(11 * time.Second)
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if method == "POST" {
		r.Header.Set("Content-Type", "application/json")
		if withCSRF {
			r.Header.Set("X-NMB-CSRF", b.csrf)
		}
	}
	r.RemoteAddr, r.Host = "127.0.0.1:40000", "localhost"
	if b.cookie != "" {
		r.Header.Set("Cookie", server.CookieName+"="+b.cookie)
	}
	local := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 80}
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, local))
	w := httptest.NewRecorder()
	b.srv.ServeHTTP(w, r)
	return w
}

func saveBody(token, name, pw string) string {
	m := map[string]string{"language": "hu", "name": name, "notify_speed": "failed", "current_password": pw}
	if token != "" {
		m["token"] = token
	}
	raw, _ := json.Marshal(m)
	return string(raw)
}

// BOT-WEB: every route is the owner's; a POST needs CSRF.
func TestOwnerAndCSRF(t *testing.T) {
	b := newBed(t)
	if w := b.do("GET", "/api/telegram", "", false); w.Code == 200 {
		t.Fatal("state without a session")
	}
	b.signIn()
	for _, p := range []string{"/api/telegram/refresh", "/api/telegram/pair", "/api/telegram/test"} {
		if w := b.do("POST", p, `{}`, false); w.Code == 202 {
			t.Fatalf("%s without CSRF", p)
		}
	}
	if w := b.do("POST", "/api/telegram/save", saveBody(tok, "Box", password), false); w.Code == 202 {
		t.Fatal("save without CSRF")
	}
	if len(b.wrote)+len(b.conf) != 0 || b.staged != "" {
		t.Fatalf("a refused request wrote: %v %v %q", b.wrote, b.conf, b.staged)
	}
}

// BOT-WEB: a save needs the password again and fields the bot takes; the token goes to its own
// file, never into the request, and nothing of it comes back.
func TestSave(t *testing.T) {
	b := newBed(t)
	b.signIn()
	for name, body := range map[string]string{
		"wrong password": saveBody(tok, "Box", "wrong"),
		"bad token":      saveBody("not-a-token", "Box", password),
		"bad name":       saveBody(tok, "Box;rm -rf", password),
		"long name":      saveBody(tok, strings.Repeat("a", 25), password),
		"bad language":   strings.Replace(saveBody(tok, "Box", password), `"hu"`, `"xx"`, 1),
		"bad notify":     strings.Replace(saveBody(tok, "Box", password), `"failed"`, `"loud"`, 1),
	} {
		if w := b.do("POST", "/api/telegram/save", body, true); w.Code == 202 {
			t.Fatalf("%s: accepted", name)
		}
	}
	if len(b.wrote)+len(b.conf) != 0 || b.staged != "" {
		t.Fatalf("a refused save wrote: %v %v %q", b.wrote, b.conf, b.staged)
	}
	checkSaveStagesToken(t, b)
	b.staged = ""
	if w := b.do("POST", "/api/telegram/save", saveBody("", "Box", password), true); w.Code != 202 || b.staged != "" || strings.Contains(b.wrote[1], `"token"`) {
		t.Fatalf("settings only: %d %q %s", w.Code, b.staged, b.wrote[1])
	}
}

// checkSaveStagesToken: an accepted save stages the token in its own file; the request the helper
// reads holds neither the token nor the password.
func checkSaveStagesToken(t *testing.T, b *bed) {
	t.Helper()
	w := b.do("POST", "/api/telegram/save", saveBody(tok, "Home box", password), true)
	if w.Code != 202 || b.staged != tok || len(b.wrote) != 1 || b.conf[0] != "hu|Home box|failed" {
		t.Fatalf("%d %s %q %v", w.Code, w.Body, b.staged, b.conf)
	}
	got, err := botact.ParseWant([]byte(b.wrote[0]))
	if err != nil || got.Action != botact.ActSave || !got.Token || strings.Contains(b.wrote[0], tok) || strings.Contains(b.wrote[0], password) {
		t.Fatalf("%+v %v %s", got, err, b.wrote[0])
	}
	if b.audits[0] != "web_telegram_save" || b.events[0] != "telegram_bot_save" {
		t.Fatalf("%v %v", b.audits, b.events)
	}
}

// BOT-WEB: the state shows only whether a token is set, never one.
func TestStateShowsNoToken(t *testing.T) {
	b := newBed(t)
	b.signIn()
	b.status = &botact.Status{Installed: true, Active: "active", TokenSet: true, Chats: 2, Configured: true}
	w := b.do("GET", "/api/telegram", "", false)
	var v area.StateView
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || v.Status == nil || !v.Status.TokenSet || v.Status.Chats != 2 || v.Helper != "ok" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "AAE") {
		t.Fatal("a token in the state")
	}
}

// BOT-WEB: pairing and the test message are rate-limited, each on its own.
func TestPairAndTestRateLimited(t *testing.T) {
	b := newBed(t)
	b.signIn()
	for _, p := range []string{"/api/telegram/pair", "/api/telegram/test"} {
		if w := b.do("POST", p, `{}`, true); w.Code != 202 {
			t.Fatalf("%s: %d %s", p, w.Code, w.Body)
		}
	}
	if w := b.do("POST", "/api/telegram/pair", `{}`, true); w.Code != http.StatusTooManyRequests {
		t.Fatalf("a second pairing within the cooldown: %d", w.Code)
	}
	if w := b.do("POST", "/api/telegram/test", `{}`, true); w.Code != http.StatusTooManyRequests {
		t.Fatalf("a second test within the cooldown: %d", w.Code)
	}
	if len(b.wrote) != 2 {
		t.Fatalf("wrote %d requests", len(b.wrote))
	}
	b.clk.Advance(area.Cooldown)
	if w := b.do("POST", "/api/telegram/pair", `{}`, true); w.Code != 202 {
		t.Fatalf("after the cooldown: %d", w.Code)
	}
	if b.events[0] != "telegram_bot_pair" || b.events[1] != "telegram_bot_test" {
		t.Fatalf("%v", b.events)
	}
}

// BOT-WEB: start and stop only; without the helper nothing is written and a staged token is
// removed.
func TestServiceAndHelper(t *testing.T) {
	b := newBed(t)
	b.signIn()
	for _, s := range []string{"restart", "enable", "", "start;stop"} {
		if w := b.do("POST", "/api/telegram/service", `{"state":"`+s+`"}`, true); w.Code == 202 {
			t.Fatalf("accepted %q", s)
		}
	}
	if w := b.do("POST", "/api/telegram/service", `{"state":"stop"}`, true); w.Code != 202 || !strings.Contains(b.wrote[0], `"action":"stop"`) {
		t.Fatalf("%d %v", w.Code, b.wrote)
	}
	b.noHelp = true
	if w := b.do("POST", "/api/telegram/save", saveBody(tok, "Box", password), true); w.Code == 202 || b.staged != "" {
		t.Fatalf("without the helper: %d %q", w.Code, b.staged)
	}
	if w := b.do("POST", "/api/telegram/pair", `{}`, true); w.Code == 202 || len(b.wrote) != 1 {
		t.Fatalf("pair without the helper: %d", w.Code)
	}
}

// BOT-WEB: a token that could not be handed over is removed again and nothing is asked.
func TestStageFailureUnstages(t *testing.T) {
	if _, err := area.New(area.Deps{}); err == nil {
		t.Fatal("an area without its parts")
	}
	b := newBed(t)
	b.signIn()
	b.stageErr = errors.New("disk full")
	if w := b.do("POST", "/api/telegram/save", saveBody(tok, "Box", password), true); w.Code == 202 || b.unstaged != 1 || len(b.wrote) != 0 {
		t.Fatalf("%d unstaged %d wrote %v", w.Code, b.unstaged, b.wrote)
	}
}

// BOT-LIVE: pairing makes the owner's one-time code (shown in the answer, handed to the helper,
// valid 10 minutes); confirming needs the password; removing names the place and last digits.
func TestPairCodeConfirmRemove(t *testing.T) {
	b := newBed(t)
	b.signIn()
	w := b.do("POST", "/api/telegram/pair", `{}`, true)
	var ans struct {
		ID    string `json:"id"`
		Code  string `json:"code"`
		Until int64  `json:"until"`
	}
	if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &ans) != nil || ans.Code != "TTTTTTTT" || ans.Until != b.clk.Wall().Unix()+botact.CodeLife {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	got, err := botact.ParseWant([]byte(b.wrote[0]))
	if err != nil || got.Action != botact.ActPair || got.Code != ans.Code {
		t.Fatalf("%+v %v", got, err)
	}
	if w := b.do("POST", "/api/telegram/confirm", `{"current_password":"wrong"}`, true); w.Code == 202 || len(b.wrote) != 1 {
		t.Fatalf("confirm with a wrong password: %d", w.Code)
	}
	if w := b.do("POST", "/api/telegram/confirm", `{"current_password":"`+password+`"}`, true); w.Code != 202 {
		t.Fatalf("confirm: %d %s", w.Code, w.Body)
	}
	if got, _ := botact.ParseWant([]byte(b.wrote[1])); got.Action != botact.ActConfirm {
		t.Fatalf("%s", b.wrote[1])
	}
	checkRemove(t, b)
}

// checkRemove: a remove names a place 0..3 and 4 digits; anything else is refused unwritten.
func checkRemove(t *testing.T, b *bed) {
	t.Helper()
	for _, body := range []string{`{"slot":4,"tail":"0007"}`, `{"slot":0,"tail":"7"}`, `{"slot":0,"tail":"abcd"}`} {
		if w := b.do("POST", "/api/telegram/remove", body, true); w.Code == 202 {
			t.Fatalf("%s taken", body)
		}
	}
	if w := b.do("POST", "/api/telegram/remove", `{"slot":1,"tail":"4542"}`, true); w.Code != 202 {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
	if got, _ := botact.ParseWant([]byte(b.wrote[2])); got.Action != botact.ActRemove || got.Slot != 1 || got.Tail != "4542" {
		t.Fatalf("%s", b.wrote[2])
	}
}
