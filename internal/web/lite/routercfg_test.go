package lite

import (
	"strings"
	"sync"
	"testing"
)

type fakeRouter struct {
	mu   sync.Mutex
	reqs []RouterRequest
}

func (f *fakeRouter) Fields() []string { return []string{"ssid", "key", "on"} }

func (f *fakeRouter) Do(r RouterRequest) ActionAnswer {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Confirm != nil {
		if a := r.Confirm(); a.Result != LoginOK {
			return ActionAnswer{Login: &a}
		}
	}
	f.reqs = append(f.reqs, r)
	return ActionAnswer{Body: map[string]string{"ok": "1"}}
}

func routerBed(t *testing.T) (*bed, *fakeAuth, *fakeRouter) {
	t.Helper()
	fa, fr := newFakeAuth(), &fakeRouter{}
	return newBed(t, func(c *Config) { c.Auth, c.Router = fa, fr }), fa, fr
}

// TestRouterApplyForm (RTUI3): the area and the fields reach the daemon, the password only its
// check; a name outside the list, a field with a line break, no area or no password is 400 and
// reaches nothing.
func TestRouterApplyForm(t *testing.T) {
	b, fa, fr := routerBed(t)
	r := b.do(post("/api/router/apply", ownOrigin), "area=wifi&password=pw-1&ssid=My+Net&key=k%40y-12345&on=1")
	if r.status != 200 || len(fr.reqs) != 1 {
		t.Fatalf("apply: %d %s", r.status, r.body)
	}
	got := fr.reqs[0]
	if got.Kind != RouterApply || got.Area != "wifi" || len(got.Fields) != 3 || got.Fields[0] != (Field{"ssid", "My Net"}) || got.Fields[1].Value != "k@y-12345" {
		t.Fatalf("request %+v", got)
	}
	if c := fa.confirms; len(c) != 1 || c[0].password != "pw-1" {
		t.Fatalf("password check %+v", c)
	}
	for _, body := range []string{
		"area=wifi&password=pw&shell=1",
		"area=wifi&password=pw&ssid=a%0Akey=x",
		"password=pw&ssid=x",
		"area=wifi&ssid=x",
		"area=wifi&password=pw&ssid=a&ssid=b",
	} {
		if r := b.do(post("/api/router/apply", ownOrigin), body); r.status != 400 {
			t.Errorf("%q: %d, want 400", body, r.status)
		}
	}
	if len(fr.reqs) != 1 {
		t.Fatalf("a refused form reached the daemon: %d", len(fr.reqs))
	}
	if r := b.do(post("/api/router/apply", "http://evil.example"), "area=wifi&password=pw&ssid=x"); r.status != 403 {
		t.Fatalf("other Origin: %d", r.status)
	}
	head := "GET /api/router HTTP/1.1\r\nHost: " + ownHost + "\r\n"
	if r := b.do(head+cookie("not-a-token"), ""); r.status != 401 {
		t.Fatalf("show without a session: %d", r.status)
	}
	if r := b.do(head+cookie(goodToken), ""); r.status != 200 || !strings.Contains(string(r.body), `"ok"`) {
		t.Fatalf("show: %d %s", r.status, r.body)
	}
}
