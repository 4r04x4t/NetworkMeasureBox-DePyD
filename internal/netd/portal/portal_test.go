package portal

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fake func(*http.Request) *http.Response

func (f fake) Do(r *http.Request) (*http.Response, error) {
	resp := f(r)
	if resp == nil {
		return nil, io.ErrUnexpectedEOF
	}
	return resp, nil
}

func answer(code int, body string, h map[string]string) *http.Response {
	r := &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
	for k, v := range h {
		r.Header.Set(k, v)
	}
	return r
}

func TestCheck(t *testing.T) {
	now := time.Unix(1000, 0)
	cases := []struct {
		name  string
		f     fake
		api   string
		state string
		url   string
	}{
		{"open", func(*http.Request) *http.Response { return answer(204, "", nil) }, "", StateOpen, ""},
		{"204 with a body is a portal", func(*http.Request) *http.Response { return answer(204, "x", nil) }, "", StatePortal, CheckURL},
		{"redirect", func(*http.Request) *http.Response {
			return answer(302, "", map[string]string{"Location": "https://portal.example/login?x=1"})
		}, "", StatePortal, "https://portal.example/login?x=1"},
		{"redirect to a non-web scheme", func(*http.Request) *http.Response {
			return answer(302, "", map[string]string{"Location": "javascript:alert(1)"})
		}, "", StatePortal, ""},
		{"page", func(*http.Request) *http.Response { return answer(200, "<html>", nil) }, "", StatePortal, CheckURL},
		{"offline", func(*http.Request) *http.Response { return nil }, "", StateOffline, ""},
		{"api captive", func(r *http.Request) *http.Response {
			if r.Header.Get("Accept") != "application/captive+json" {
				return nil
			}
			return answer(200, `{"captive":true,"user-portal-url":"https://portal.example/","seconds-remaining":5}`, nil)
		}, "https://api.example/c", StatePortal, "https://portal.example/"},
		{"api not captive, check decides", func(r *http.Request) *http.Response {
			if r.URL.Host == "api.example" {
				return answer(200, `{"captive":false}`, nil)
			}
			return answer(204, "", nil)
		}, "https://api.example/c", StateOpen, ""},
		{"api over http is not asked", func(r *http.Request) *http.Response {
			if r.URL.Host == "api.example" {
				return answer(200, `{"captive":true}`, nil)
			}
			return answer(204, "", nil)
		}, "http://api.example/c", StateOpen, ""},
	}
	for _, c := range cases {
		r := Check(context.Background(), c.f, c.api, now)
		if r.State != c.state || r.URL != c.url {
			t.Errorf("%s: %+v", c.name, r)
		}
	}
}

const terms = `<html><head><title>Hotel Wi-Fi</title><script>var a="secret text"</script></head><body>
<p>Terms: be nice.</p><form method="post" action="/login?sid=1">
<input type="hidden" name="token" value="t1"><label>Room <input name="room" required></label>
<input type="checkbox" name="accept"><input type="submit" name="go" value="Connect"></form></body></html>`

func page(t *testing.T, s string) Page {
	t.Helper()
	u, _ := url.Parse("http://portal.example/start")
	return Parse(strings.NewReader(s), u)
}

func TestParse(t *testing.T) {
	p := page(t, terms)
	if p.Title != "Hotel Wi-Fi" || strings.Contains(p.Text, "secret") || !strings.Contains(p.Text, "Terms: be nice.") {
		t.Fatalf("text: %+v", p)
	}
	if len(p.Forms) != 1 || p.Forms[0].Action != "http://portal.example/login?sid=1" || p.Forms[0].Method != "POST" {
		t.Fatalf("form: %+v", p.Forms)
	}
	f := p.Forms[0].Fields
	if len(f) != 4 || f[0].Value != "t1" || f[1].Name != "room" || !f[1].Required || f[1].Label != "Room" {
		t.Fatalf("fields: %+v", f)
	}
	if p.Payment || p.Human {
		t.Fatal("plain terms are neither payment nor a person check")
	}
	pay := page(t, `<form action="/pay"><input name="card_number" autocomplete="cc-number"></form>`)
	if !pay.Payment || !pay.Forms[0].Fields[0].Payment {
		t.Fatal("card field not seen")
	}
	h := page(t, `<form action="/x"><div class="g-recaptcha"></div></form>`)
	if !h.Human {
		t.Fatal("captcha not seen")
	}
	bad := page(t, `<form action="javascript:x()"><input name="a"></form>`)
	if bad.Forms[0].Action != "" {
		t.Fatal("a script action must not be usable")
	}
}

func TestFingerprintAndAuto(t *testing.T) {
	p := page(t, terms)
	fp := p.Fingerprint(0)
	if fp == "" || page(t, strings.Replace(terms, "t1", "t2", 1)).Fingerprint(0) != fp {
		t.Fatal("a new hidden token must not change the fingerprint")
	}
	if page(t, strings.Replace(terms, "be nice", "pay more", 1)).Fingerprint(0) == fp {
		t.Fatal("changed terms must change it")
	}
	if page(t, strings.Replace(terms, `sid=1`, `sid=2`, 1)).Fingerprint(0) != fp {
		t.Fatal("the action's query is a session token")
	}
	l := &Login{Network: "Hotel", Fingerprint: fp, Values: Keep(p, 0, map[string]string{"room": "12", "accept": "on", "go": ""}), Auto: true}
	s, why := Auto(page(t, strings.Replace(terms, "t1", "t9", 1)), l)
	if why != "" || s.Values.Get("token") != "t9" || s.Values.Get("room") != "12" || s.Values.Get("accept") != "on" || s.Values.Get("go") != "Connect" {
		t.Fatalf("auto: %q %v", why, s.Values)
	}
	if _, why := Auto(page(t, strings.Replace(terms, `name="accept"`, `name="accept2"`, 1)), l); why != RefuseChanged {
		t.Fatalf("new field: %q", why)
	}
	if _, why := Auto(page(t, terms+`<input name="cvv">`), l); why != RefuseChanged && why != RefusePayment {
		t.Fatalf("payment: %q", why)
	}
	if _, why := Auto(page(t, strings.Replace(terms, "<p>", `<p class="h-captcha">`, 1)), l); why != RefuseHuman {
		t.Fatalf("captcha: %q", why)
	}
	l.Auto = false
	if _, why := Auto(p, l); why != RefuseOff {
		t.Fatal("auto off must refuse")
	}
	if Keep(page(t, `<form action="/p"><input name="cardnumber"><input name="u"></form>`), 0, map[string]string{"cardnumber": "4111", "u": "x"}) != nil {
		t.Fatal("nothing is kept of a payment page")
	}
}

func TestVault(t *testing.T) {
	d := t.TempDir()
	v := Vault{KeyFile: filepath.Join(d, "key"), File: filepath.Join(d, "logins")}
	in := map[string]Login{"Hotel": {Network: "Hotel", Fingerprint: "f", Values: map[string]string{"room": "12"}}}
	if err := v.Save(in); err != nil {
		t.Fatal(err)
	}
	out, err := v.Load()
	if err != nil || out["Hotel"].Values["room"] != "12" {
		t.Fatalf("%v %+v", err, out)
	}
	if b, _ := readAll(v.File); strings.Contains(b, "12\"") || strings.Contains(b, "room") {
		t.Fatal("the store must not hold the plain login")
	}
	w := Vault{KeyFile: filepath.Join(d, "other"), File: v.File}
	if o, _ := w.Load(); len(o) != 0 {
		t.Fatal("another key must open nothing")
	}
}

func readAll(p string) (string, error) {
	f, err := http.Dir(filepath.Dir(p)).Open(filepath.Base(p))
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(f)
	return string(b), err
}
