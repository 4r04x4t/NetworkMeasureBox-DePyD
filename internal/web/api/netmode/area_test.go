//go:build !router

package netmode_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/websrv"
	area "nmb/internal/web/api/netmode"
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
	calls  []area.Request
	reply  area.Reply
	nets   []area.NetRequest
	nreply area.NetReply
	audits []string
	cookie string
	csrf   string
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), nil), reply: area.Reply{Applied: true, ConfirmBy: 7}}
	b.srv = websrv.General(t, b.clk, password, hashRounds)
	a, err := area.New(area.Deps{
		Status: func(context.Context) (any, error) { return map[string]string{"active": "standalone"}, nil },
		Call: func(_ context.Context, q area.Request) (area.Reply, error) {
			b.calls = append(b.calls, q)
			return b.reply, nil
		},
		Net: func(_ context.Context, q area.NetRequest) (area.NetReply, error) {
			b.nets = append(b.nets, q)
			return b.nreply, nil
		},
		Part: func(_ context.Context, name string) (any, error) {
			return map[string]string{"part": name, "state": "ready"}, nil
		},
		ID:    func() (string, error) { return "id1", nil },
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

func errCode(w *httptest.ResponseRecorder) string {
	var m struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	return m.Error.Code
}

// The owner only; the switch needs CSRF, the password and a valid shape before nmb-netd is asked.
func TestModeArea(t *testing.T) {
	b := newBed(t)
	set := `{"mode":"router","lan":"eth0","wan":"eth1","current_password":"` + password + `"}`
	if w := b.do("POST", "/api/network/mode", set, true); w.Code == 200 {
		t.Fatal("a switch without a session")
	}
	b.signIn()
	if w := b.do("GET", "/api/network/mode", "", false); w.Code != 200 || !strings.Contains(w.Body.String(), "standalone") {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/api/network/mode", set, false); errCode(w) != server.CodeCSRF {
		t.Fatalf("no CSRF: %d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/api/network/mode", strings.Replace(set, password, "wrong", 1), true); errCode(w) != server.CodeBadCredentials {
		t.Fatalf("wrong password: %d %s", w.Code, w.Body)
	}
	for _, bad := range []string{`{"mode":"router","lan":"eth0","current_password":"x"}`, `{"mode":"bridge","current_password":"x"}`,
		`{"mode":"standalone","lan":"eth0","current_password":"x"}`, `{"mode":"router","lan":"a b","wan":"c","current_password":"x"}`} {
		if w := b.do("POST", "/api/network/mode", bad, true); w.Code != 400 {
			t.Errorf("%s: %d %s", bad, w.Code, w.Body)
		}
	}
	if len(b.calls) != 0 {
		t.Fatalf("netd asked before the checks: %+v", b.calls)
	}
}

// A switch, its confirm and a refusal reach nmb-netd; the audit line has no link names.
func TestModeAreaCalls(t *testing.T) {
	b := newBed(t)
	b.signIn()
	set := `{"mode":"router","lan":"eth0","wan":"eth1","current_password":"` + password + `"}`
	w := b.do("POST", "/api/network/mode", set, true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"change_id":"id1"`) || b.calls[0].WAN != "eth1" || b.calls[0].ChangeID != "id1" {
		t.Fatalf("set: %d %s %+v", w.Code, w.Body, b.calls)
	}
	if w := b.do("POST", "/api/network/mode/confirm", `{"change_id":"id1"}`, true); w.Code != 200 || !b.calls[1].Confirm {
		t.Fatalf("confirm: %d %s", w.Code, w.Body)
	}
	b.reply = area.Reply{Code: "link_missing"}
	if w := b.do("POST", "/api/network/mode", set, true); w.Code != 400 || !strings.Contains(w.Body.String(), "link_missing") {
		t.Fatalf("refusal: %d %s", w.Code, w.Body)
	}
	for _, a := range b.audits {
		if strings.Contains(a, "eth") {
			t.Fatalf("a link in the audit: %s", a)
		}
	}
}

// The settings: owner, CSRF and the password before nmb-netd is asked; only the sent keys go;
// the password is never answered; refusals name their key.
// checkSettingsRefused: no CSRF, a wrong password, nothing to change and an unknown member are
// refused before netd is asked.
func checkSettingsRefused(t *testing.T, b *bed, set string) {
	t.Helper()
	cur := `"current_password":"` + password + `"`
	for _, c := range []struct {
		name, body string
		csrf       bool
		ok         func(*httptest.ResponseRecorder) bool
	}{
		{"no CSRF", set, false, func(w *httptest.ResponseRecorder) bool { return errCode(w) == server.CodeCSRF }},
		{"wrong password", strings.Replace(set, password, "wrong", 1), true,
			func(w *httptest.ResponseRecorder) bool { return errCode(w) == server.CodeBadCredentials }},
		{"nothing to change", "{" + cur + "}", true, func(w *httptest.ResponseRecorder) bool { return w.Code == 400 }},
		{"unknown member", `{"lacp_rate":"x",` + cur + "}", true, func(w *httptest.ResponseRecorder) bool { return w.Code == 400 }},
	} {
		if w := b.do("POST", "/api/network/settings", c.body, c.csrf); !c.ok(w) {
			t.Fatalf("%s: %d %s", c.name, w.Code, w.Body)
		}
	}
	if len(b.nets) != 1 {
		t.Fatalf("netd asked before the checks: %+v", b.nets)
	}
}

// checkSettingsSet: an accepted change reaches netd with its values; neither the answer nor the
// audit holds a value.
func checkSettingsSet(t *testing.T, b *bed, set string) {
	t.Helper()
	b.nreply = area.NetReply{Applied: true, ConfirmBy: 9}
	w := b.do("POST", "/api/network/settings", set, true)
	q := b.nets[len(b.nets)-1]
	if w.Code != 200 || q.Op != "set" || q.ChangeID != "id1" || len(q.Values) != 2 || q.Values["gateway_ip"] != "10.1.0.1" ||
		!strings.Contains(w.Body.String(), `"change_id":"id1"`) || strings.Contains(w.Body.String(), "pw on the wire") {
		t.Fatalf("set: %d %s %+v", w.Code, w.Body, q)
	}
	for _, a := range b.audits {
		if strings.Contains(a, "pw on") || strings.Contains(a, "10.1.0.1") {
			t.Fatalf("audit holds a value: %s", a)
		}
	}
}

func TestSettingsArea(t *testing.T) {
	b := newBed(t)
	b.signIn()
	b.nreply = area.NetReply{Values: map[string]string{"gateway_ip": "10.0.0.1", "pppoe_password": "set"}, Locked: []string{"wan_proto"}}
	if w := b.do("GET", "/api/network/settings", "", false); w.Code != 200 || !strings.Contains(w.Body.String(), `"locked":["wan_proto"]`) {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}
	set := `{"gateway_ip":"10.1.0.1","pppoe_password":"pw on the wire","current_password":"` + password + `"}`
	checkSettingsRefused(t, b, set)
	checkSettingsSet(t, b, set)
	if w := b.do("POST", "/api/network/settings/confirm", `{"change_id":"id1"}`, true); w.Code != 200 || b.nets[len(b.nets)-1].Op != "confirm" {
		t.Fatalf("confirm: %d %s", w.Code, w.Body)
	}
	b.nreply = area.NetReply{Code: "locked_by_file", Key: "gateway_ip"}
	if w := b.do("POST", "/api/network/settings", set, true); w.Code != 400 || !strings.Contains(w.Body.String(), "locked_by_file") ||
		!strings.Contains(w.Body.String(), "gateway_ip") {
		t.Fatalf("refusal: %d %s", w.Code, w.Body)
	}
}
