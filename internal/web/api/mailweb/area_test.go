//go:build !router

package mailweb_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/mail"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/websrv"
	area "nmb/internal/web/api/mailweb"
	"nmb/internal/web/server"
)

func TestMain(m *testing.M) { host.Main(m) }

const password = "correct horse battery"

type bed struct {
	t            *testing.T
	clk          *fake.FakeClock
	srv          *server.Server
	mu           sync.Mutex
	conf         area.Config
	secret       []byte
	saves        int
	raw          []string
	pw           []string
	sendErr      error
	events       []string
	cookie, csrf string
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC), nil)}
	b.srv = websrv.General(t, b.clk, password, 10000)
	a, err := area.New(context.Background(), area.Deps{
		Load: func() (area.Config, error) { b.mu.Lock(); defer b.mu.Unlock(); return b.conf, nil },
		Save: func(c area.Config, p []byte) error {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.conf, b.saves = c, b.saves+1
			if p != nil {
				b.secret = append([]byte(nil), p...)
			}
			return nil
		},
		Password: func() ([]byte, error) { b.mu.Lock(); defer b.mu.Unlock(); return append([]byte(nil), b.secret...), nil },
		Report: func(context.Context, time.Duration, string) (area.Report, error) {
			return area.Report{Subject: "Report\r\nBcc: evil@example.test", Text: "t", HTML: []byte("<p>d</p>"), CSV: []byte("a\n"),
				HTMLName: "d.html", CSVName: "p.csv"}, nil
		},
		Send: func(_ context.Context, s mail.Server, _ string, _ []string, raw []byte) error {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.raw, b.pw = append(b.raw, string(raw)), append(b.pw, string(s.Password))
			return b.sendErr
		},
		Random: func(p []byte) error { clear(p); return nil },
		Now:    b.clk.Wall,
		Audit:  func(string, []string) {},
		Event: func(k, _ string, p map[string]any) {
			b.mu.Lock()
			defer b.mu.Unlock()
			raw, _ := json.Marshal(p)
			b.events = append(b.events, k+" "+string(raw))
		},
		Langs:  []string{"en", "de"},
		Window: func(s string) (time.Duration, bool) { return 24 * time.Hour, s == "24h" },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Register(b.srv); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *bed) signIn() {
	a := b.do("POST", "/api/auth/login", `{"username":"admin","password":"`+password+`"}`)
	var s struct {
		CSRF string `json:"csrf"`
	}
	_ = json.Unmarshal(a.Body.Bytes(), &s)
	b.csrf = s.CSRF
	b.cookie, _, _ = strings.Cut(strings.TrimPrefix(a.Header().Get("Set-Cookie"), server.CookieName+"="), ";")
}

func (b *bed) do(method, target, body string) *httptest.ResponseRecorder {
	b.clk.Advance(11 * time.Second)
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if method == "POST" {
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-NMB-CSRF", b.csrf)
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

func save(to, pw, cur string) string {
	m := map[string]any{"host": "smtp.example.test", "port": 587, "from": "box@example.test", "to": to, "user": "u", "current_password": cur}
	if pw != "-" {
		m["password"] = pw
	}
	raw, _ := json.Marshal(m)
	return string(raw)
}

// wait is the background send's end.
func (b *bed) wait() area.Last {
	for range 200 {
		var v area.StateView
		_ = json.Unmarshal(b.do("GET", "/api/mail", "").Body.Bytes(), &v)
		if v.Last != nil && v.Last.Outcome != "running" {
			return *v.Last
		}
		time.Sleep(5 * time.Millisecond)
	}
	b.t.Fatal("no outcome")
	return area.Last{}
}

// A save needs the password again and plain addresses; a header in an address is refused; the
// mail password is kept by the mark and never shown.
func TestSave(t *testing.T) {
	b := newBed(t)
	if w := b.do("GET", "/api/mail", ""); w.Code == 200 {
		t.Fatal("state without a session")
	}
	b.signIn()
	for name, body := range map[string]string{
		"wrong password": save("o@example.test", "s", "wrong"),
		"CRLF in to":     save("o@example.test\r\nBcc: e@example.test", "s", password),
		"display name":   save("Owner <o@example.test>", "s", password),
		"bad from":       strings.Replace(save("o@example.test", "s", password), "box@example.test", "box@example.test\\nBcc: e@x.test", 1),
		"bad host":       strings.Replace(save("o@example.test", "s", password), "smtp.example.test", "smtp.example.test\\r\\nX", 1),
	} {
		if w := b.do("POST", "/api/mail/save", body); w.Code == 200 {
			t.Fatalf("%s: accepted", name)
		}
	}
	if b.saves != 0 {
		t.Fatal("a refused save wrote")
	}
	if w := b.do("POST", "/api/mail/save", save("o@example.test, p@example.test", "s3cret", password)); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/api/mail/save", save("o@example.test", area.KeepMark, password)); w.Code != 200 || string(b.secret) != "s3cret" {
		t.Fatal("the mark did not keep the password")
	}
	w := b.do("GET", "/api/mail", "")
	if strings.Contains(w.Body.String(), "s3cret") || !strings.Contains(w.Body.String(), `"password_set":true`) {
		t.Fatal(w.Body.String())
	}
}

// The test and the dossier mails are sent in the background, rate-limited, each with an events
// row; a subject with a line break is refused before anything is sent.
func TestSendAndLimits(t *testing.T) {
	b := newBed(t)
	b.signIn()
	if w := b.do("POST", "/api/mail/test", `{}`); w.Code < 400 {
		t.Fatalf("unset server: %d", w.Code)
	}
	b.do("POST", "/api/mail/save", save("o@example.test", "s3cret", password))
	if w := b.do("POST", "/api/mail/test", `{}`); w.Code != 202 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if l := b.wait(); l.Outcome != "ok" || l.Sent != 1 || b.pw[0] != "s3cret" || !strings.Contains(b.raw[0], "To: o@example.test\r\n") {
		t.Fatalf("%+v", l)
	}
	checkSend(t, b)
	checkDayLimit(t, b)
}

// checkSend: a second send waits for the cooldown; a bad window is refused; a subject with a line
// break fails before anything is sent; each send has one events row without an address.
func checkSend(t *testing.T, b *bed) {
	t.Helper()
	if w := b.do("POST", "/api/mail/test", `{}`); w.Code != 429 {
		t.Fatalf("cooldown: %d", w.Code)
	}
	b.clk.Advance(area.Cooldown)
	if w := b.do("POST", "/api/mail/send", `{"window":"99x","lang":"en"}`); w.Code == 202 {
		t.Fatal("bad window")
	}
	if w := b.do("POST", "/api/mail/send", `{"window":"24h","lang":"en"}`); w.Code != 202 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if l := b.wait(); l.Outcome != "failed" || l.Reason != "invalid" || len(b.raw) != 1 {
		t.Fatalf("header subject: %+v", l)
	}
	if len(b.events) != 2 || !strings.HasPrefix(b.events[0], area.EventSent) || !strings.HasPrefix(b.events[1], area.EventFailed) ||
		strings.Contains(strings.Join(b.events, ""), "@") {
		t.Fatalf("%v", b.events)
	}
}

// checkDayLimit: past MaxPerDay sends of a day, a send is refused.
func checkDayLimit(t *testing.T, b *bed) {
	t.Helper()
	for range area.MaxPerDay {
		b.clk.Advance(area.Cooldown)
		if w := b.do("POST", "/api/mail/test", `{}`); w.Code != 202 {
			if w.Code != 429 {
				t.Fatalf("%d", w.Code)
			}
			return
		}
		b.wait()
	}
	t.Fatal("no day limit")
}
