//go:build !router

package shellsw_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nmb/internal/remote"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/websrv"
	area "nmb/internal/web/api/shellsw"
	"nmb/internal/web/server"
)

func TestMain(m *testing.M) { host.Main(m) }

const (
	password   = "correct horse battery"
	hashRounds = 10000
)

type bed struct {
	t      *testing.T
	clk    *fake.FakeClock
	srv    *server.Server
	st     remote.Status
	wrote  []string
	peer   string
	audits []string
	cookie string
	csrf   string
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil), peer: "127.0.0.1:40000"}
	b.srv = websrv.General(t, b.clk, password, hashRounds)
	a, err := area.New(area.Deps{
		Status: func() (remote.Status, error) { s := b.st; s.Checked = b.clk.Wall().Unix(); return s, nil },
		Write:  func(p []byte) error { b.wrote = append(b.wrote, string(p)); return nil },
		Random: func(p []byte) error {
			for i := range p {
				p[i] = 0xab
			}
			return nil
		},
		Now:   b.clk.Wall,
		Audit: func(e string, n []string) { b.audits = append(b.audits, e+":"+strings.Join(n, ",")) }})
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
	r.RemoteAddr, r.Host = b.peer, "localhost"
	if b.cookie != "" {
		r.Header.Set("Cookie", server.CookieName+"="+b.cookie)
	}
	local := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 80}
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, local))
	w := httptest.NewRecorder()
	b.srv.ServeHTTP(w, r)
	return w
}

func errCode(w *httptest.ResponseRecorder) string {
	var m struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	return m.Error.Code
}

func issueCode(w *httptest.ResponseRecorder) string {
	var m struct {
		Error struct {
			Issues []struct {
				Code string `json:"code"`
			} `json:"issues"`
		} `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	if len(m.Error.Issues) == 0 {
		return ""
	}
	return m.Error.Issues[0].Code
}

// Off over the loopback (a port forward of the server itself) is refused; keys only without a
// key is refused; a wrong password writes nothing; a good change writes one closed request.
func TestSetRules(t *testing.T) {
	b := newBed(t)
	b.signIn()
	off := `{"enabled":false,"keys_only":false,"current_password":"` + password + `"}`
	if w := b.do("POST", "/api/system/remote-shell", off, true); issueCode(w) != "over_ssh" {
		t.Fatalf("off over the loopback: %d %s", w.Code, w.Body)
	}
	ko := `{"enabled":true,"keys_only":true,"current_password":"` + password + `"}`
	if w := b.do("POST", "/api/system/remote-shell", ko, true); issueCode(w) != "no_key" {
		t.Fatalf("keys only without a key: %d %s", w.Code, w.Body)
	}
	b.st.Accounts = 1
	if w := b.do("POST", "/api/system/remote-shell", strings.Replace(ko, password, "wrong", 1), true); errCode(w) != server.CodeBadCredentials {
		t.Fatalf("wrong password: %d %s", w.Code, w.Body)
	}
	if len(b.wrote) != 0 {
		t.Fatalf("a refused change wrote: %v", b.wrote)
	}
	w := b.do("POST", "/api/system/remote-shell", ko, true)
	if w.Code != 202 || len(b.wrote) != 1 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	got, err := remote.ParseWant([]byte(b.wrote[0]))
	if err != nil || !got.Enabled || !got.KeysOnly || got.ID != "abababababababab" {
		t.Fatalf("%+v %v %s", got, err, b.wrote[0])
	}
	if strings.Contains(b.wrote[0], password) {
		t.Fatal("the password reached the request file")
	}
}

func TestConfirm(t *testing.T) {
	b := newBed(t)
	b.signIn()
	if w := b.do("POST", "/api/system/remote-shell/confirm", `{"id":"abababababababab"}`, true); issueCode(w) != "no_pending" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	b.st.PendingID = "abababababababab"
	if w := b.do("POST", "/api/system/remote-shell/confirm", `{"id":"abababababababab"}`, true); w.Code != 202 || !strings.Contains(b.wrote[0], `"confirm":true`) {
		t.Fatalf("%d %s %v", w.Code, w.Body, b.wrote)
	}
	if w := b.do("POST", "/api/system/remote-shell/confirm", `{"id":"ABABABABABABABAB"}`, true); w.Code == 202 {
		t.Fatal("a bad id")
	}
}

func TestGet(t *testing.T) {
	b := newBed(t)
	if w := b.do("GET", "/api/system/remote-shell", "", false); w.Code == 200 {
		t.Fatal("without a session")
	}
	b.signIn()
	b.st.Running = true
	w := b.do("GET", "/api/system/remote-shell", "", false)
	if body := w.Body.String(); w.Code != 200 || !strings.Contains(body, `"running":true`) || !strings.Contains(body, `"over_ssh":true`) || !strings.Contains(body, `"helper":"ok"`) {
		t.Fatalf("%d %s", w.Code, body)
	}
}
