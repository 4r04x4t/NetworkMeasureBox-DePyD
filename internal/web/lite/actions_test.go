package lite

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

// Package RT-WEB-2 in the server: the five action routes behind the session and the Origin, the
// body limit per route, the form's rules, and how an action's answer is written. What an action
// does is tested in internal/routerd.

// fakeActions records what reached the daemon and answers with one fixed answer.
type fakeActions struct {
	mu     sync.Mutex
	calls  []string
	fields []Field
	// sessions are the session numbers of the requests, in their order
	sessions []uint64
	confirm  bool // Save and Reset ask for the password
	answer   ActionAnswer
}

func (f *fakeActions) Fields() []string { return []string{"server", "port", "duration"} }

func (f *fakeActions) note(name string, confirm Confirm) ActionAnswer {
	f.mu.Lock()
	f.calls = append(f.calls, name)
	ask, ans := f.confirm && confirm != nil, f.answer
	f.mu.Unlock()
	if ask {
		if got := confirm(); got.Result != LoginOK {
			return ActionAnswer{Login: &got}
		}
	}
	return ans
}

func (f *fakeActions) Do(r ActionRequest) ActionAnswer {
	f.mu.Lock()
	f.sessions = append(f.sessions, r.Session)
	if r.Kind == ActionSave {
		f.fields = append([]Field(nil), r.Fields...)
	}
	f.mu.Unlock()
	return f.note([]string{"settings", "save", "reset", "run", "stop", "system", "prepare", "flash", "cancel", "factory"}[r.Kind], r.Confirm)
}

func (f *fakeActions) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func actionBed(t *testing.T) (*bed, *fakeAuth, *fakeActions) {
	t.Helper()
	fa, act := newFakeAuth(), &fakeActions{answer: ActionAnswer{Body: map[string]int{"ok": 1}}}
	return newBed(t, func(c *Config) { c.Auth, c.Actions = fa, act }), fa, act
}

// post is the head of a POST with a session; origin "" sends none.
func post(path, origin string) string {
	h := "POST " + path + " HTTP/1.1\r\nHost: " + ownHost + "\r\nContent-Type: " + typeForm + "\r\n" + cookie(goodToken)
	if origin != "" {
		h += "\r\nOrigin: " + origin
	}
	return h
}

// bodyFor is a body the route takes ("" for a route that takes none).
func bodyFor(e routeEntry) string {
	if e.body == 0 {
		return ""
	}
	return "password=secret-password-1"
}

// TestEveryPostNeedsOwnOrigin (RTWEB2-R4, attack 1; KF-0077): every POST of the route table is
// refused 403 without an Origin, with null, with another host, with https and with another port,
// whatever the session; nothing reaches the login or an action. Python took a POST without
// Origin and Referer.
func TestEveryPostNeedsOwnOrigin(t *testing.T) {
	b, fa, act := actionBed(t)
	posts := 0
	for _, e := range routes() {
		if e.method != methodPost {
			continue
		}
		posts++
		for _, origin := range []string{"", "null", "http://evil.example", "https://" + ownHost, "http://127.0.0.1:9999", "http://" + ownHost + "/"} {
			if r := b.do(post(e.path, origin), bodyFor(e)); r.status != 403 {
				t.Errorf("POST %s with Origin %q: %d", e.path, origin, r.status)
			}
		}
		fa.set(goodToken, true) // the logout of this walk ended it
		if r := b.do(post(e.path, ownOrigin), bodyFor(e)); r.status == 403 || r.status == 401 {
			t.Errorf("POST %s with its own Origin: 403", e.path)
		}
	}
	if posts != 13 {
		t.Errorf("%d POST routes, the briefs name 13 (login, logout, four actions, RTUI3 router apply and confirm, five system routes of RTUI2)", posts)
	}
	// the upload reaches no action here: the fake is no Uploader (404)
	if n := len(act.called()); n != 8 || len(fa.tries()) != 1 {
		t.Errorf("%d actions and %d logins ran; only the requests with the own Origin may", n, len(fa.tries()))
	}
}

// TestActionRoutesNeedSession (RTWEB2-R4, attack 2): each of the five routes answers 401 without
// a cookie, with one that is no session and with one that was logged out; no action runs.
func TestActionRoutesNeedSession(t *testing.T) {
	b, fa, act := actionBed(t)
	fa.set(otherToken, false)
	routes := map[string]string{"/api/settings": "", "/api/settings/save": "password=secret-password-1&port=5201",
		"/api/settings/reset": "password=secret-password-1", "/api/speed/run": "", "/api/speed/stop": ""}
	for path, body := range routes {
		method := "POST"
		if path == "/api/settings" {
			method = "GET"
		}
		head := method + " " + path + " HTTP/1.1\r\nHost: " + ownHost + "\r\nOrigin: " + ownOrigin + "\r\nContent-Type: " + typeForm
		for _, c := range []string{"", "\r\n" + cookie(otherToken), "\r\n" + cookie("not-a-token")} {
			checkUnauthorized(t, path, b.do(head+c, body))
		}
	}
	if n := len(act.called()); n != 0 {
		t.Fatalf("%d actions ran without a session", n)
	}
}

// TestBodyLimitPerRoute (RTWEB2-R5, attack 4): a body one byte over its route's limit is refused
// by its length before it is read, a body on a route that takes none is 400, as are two
// Content-Length headers and a chunked body; a body at the limit reaches the route.
func TestBodyLimitPerRoute(t *testing.T) {
	b, _, act := actionBed(t)
	limits := map[string]int{"/api/login": 256, "/api/logout": 0, "/api/settings/save": 1024, "/api/settings/reset": 512,
		"/api/speed/run": 0, "/api/speed/stop": 0, "/api/system/firmware/prepare": 1024, "/api/system/firmware/upload": MaxUpload,
		"/api/system/firmware/flash": 512, "/api/system/firmware/cancel": 0, "/api/system/factory-reset": 512,
		"/api/router/apply": 1024, "/api/router/confirm": 0}
	for _, e := range routes() {
		if e.method != methodPost {
			continue
		}
		if e.stream { // TestUploadRoute sends the bodies of the streamed route
			continue
		}
		if want, ok := limits[e.path]; !ok || want != e.body {
			t.Errorf("%s: body limit %d, the brief's is %d (%v)", e.path, e.body, want, ok)
		}
		over, want := passwordField+"="+strings.Repeat("a", e.body), 431
		if e.body == 0 {
			over, want = "x", 400
		}
		if r := b.do(post(e.path, ownOrigin), over[:e.body+1]); r.status != want {
			t.Errorf("%s with %d bytes: %d, want %d", e.path, e.body+1, r.status, want)
		}
	}
	if n := len(act.called()); n != 0 {
		t.Fatalf("%d actions ran on a body over the limit", n)
	}
	checkMalformedBodies(t, b, act)
}

// checkMalformedBodies: two Content-Length headers, a chunked body, a length that is no number
// or has too many digits never reach an action; a body exactly at the limit does.
func checkMalformedBodies(t *testing.T, b *bed, act *fakeActions) {
	t.Helper()
	head, body := post("/api/settings/save", ownOrigin), "password=secret-password-1&port=5201"
	for name, c := range map[string][2]string{"Content-Length twice": {head + "\r\nContent-Length: 4", body}, "chunked": {head + "\r\nTransfer-Encoding: chunked", body},
		"a length that is no number": {head + "\r\nContent-Length: 1e1", ""}, "five digits": {head + "\r\nContent-Length: 00010", ""}} {
		if r := b.do(c[0], c[1]); r.status != 400 && r.status != 431 {
			t.Errorf("%s: %d", name, r.status)
		}
	}
	if n := len(act.called()); n != 0 {
		t.Fatalf("%d actions ran on a malformed body", n)
	}
	at := "password=" + strings.Repeat("a", maxSaveBody-len("password=&port=1")) + "&port=1"
	if r := b.do(head, at); r.status != 200 || len(at) != maxSaveBody {
		t.Errorf("a body of %d bytes: %d", len(at), r.status)
	}
}

// TestSaveFormRules (RTWEB2-R5, R7, attack 5): the form type only; the password and at least the
// names of the fixed list, each once; a name outside it, a field twice, a broken escape or a
// control character in a value (which could add a line or a section to the stored file) is 400
// and never reaches the daemon. A good form reaches it without the password among the fields.
func TestSaveFormRules(t *testing.T) {
	b, fa, act := actionBed(t)
	head := post("/api/settings/save", ownOrigin)
	for _, body := range []string{
		"port=5201", "password=", "password=secret-password-1&web.enabled=true", "password=secret-password-1&data_cap.wired_mb=1",
		"password=secret-password-1&iperf.extra_servers=192.0.2.1", "password=secret-password-1&port=1&port=2",
		"password=a&password=b&port=1", "password=secret-password-1&port=5201%0a[web]", "password=secret-password-1&port=5201%0d",
		"password=secret-password-1&port=52%0001", "password=secret-password-1&port=%zz", "password=secret-password-1&port",
		"password=secret-password-1&port=1=2", "password=secret-password-1&server=a%7f", `{"password":"secret-password-1","port":1}`,
		"password=secret-password-1&port=1&", "password=secret-password-1&Port=1",
	} {
		if r := b.do(head, body); r.status != 400 || bytes.Contains(r.body, []byte("secret")) {
			t.Errorf("%q: %d %s", body, r.status, r.body)
		}
	}
	if r := b.do(strings.Replace(head, typeForm, "application/json", 1), "password=secret-password-1&port=1"); r.status != 400 {
		t.Errorf("another content type: %d", r.status)
	}
	if n := len(act.called()); n != 0 || len(fa.confirmed()) != 0 {
		t.Fatalf("%d bad forms reached the daemon, %d the login", n, len(fa.confirmed()))
	}
	act.confirm = true
	r := b.do(head, "port=5201&password=correct+horse%21battery&server=192.0.2.7")
	want := []Field{{"port", "5201"}, {"server", "192.0.2.7"}}
	if r.status != 200 || len(act.fields) != 2 || act.fields[0] != want[0] || act.fields[1] != want[1] {
		t.Fatalf("good form: %d, fields %+v", r.status, act.fields)
	}
	got := fa.confirmed()
	if len(got) != 1 || got[0] != (confirmCall{private4(20), goodToken, "correct horse!battery"}) {
		t.Fatalf("Confirm got %+v", got)
	}
	if r := b.do(post("/api/settings/reset", ownOrigin), "password=correct+horse%21battery&port=1"); r.status != 400 {
		t.Errorf("a reset with a setting: %d", r.status)
	}
}

// TestActionAnswers: every outcome of an action has its status, code and key; a refused field
// names the field and the reason; a failed password check keeps the session (no cookie is
// cleared) and is not login_required; nothing of the password comes back.
func TestActionAnswers(t *testing.T) {
	b, fa, act := actionBed(t)
	for _, c := range []struct {
		ans    ActionAnswer
		status int
		code   string
		retry  string
	}{
		{ActionAnswer{Body: map[string]int{"job_id": 7}, Accepted: ActAccepted}, 202, "", ""},
		{ActionAnswer{Code: ActActionsOff}, 403, "actions_off", ""},
		{ActionAnswer{Code: ActRateLimited, Retry: 9500 * time.Millisecond}, 429, "rate_limited", "10"},
		{ActionAnswer{Code: ActBusy, Retry: time.Second}, 429, "busy", "1"},
		{ActionAnswer{Code: ActQueueFull}, 409, "busy", ""},
		{ActionAnswer{Code: ActAlreadyAsked}, 409, "already_asked", ""},
		{ActionAnswer{Code: ActNotConfigured}, 409, "not_configured", ""},
		{ActionAnswer{Code: ActNoStick}, 503, "no_data_stick", "2"},
		{ActionAnswer{Code: ActStoreFailed}, 503, "store_failed", "2"},
		{ActionAnswer{Code: ActUnavailable}, 503, "unavailable", "2"},
		{ActionAnswer{Code: "something_new"}, 503, "unavailable", "2"},
	} {
		act.answer = c.ans
		r := b.do(post("/api/speed/run", ownOrigin), "")
		var e apiError
		_ = json.Unmarshal(r.body, &e)
		if r.status != c.status || e.Code != c.code || r.header["retry-after"] != c.retry || r.header["cache-control"] != cacheNever {
			t.Errorf("%+v: %d %s %v", c.ans, r.status, r.body, r.header)
		}
		if c.code != "" && e.Key == "" {
			t.Errorf("%s: no text key: %s", c.code, r.body)
		}
	}
	checkInvalidAndReauth(t, b, fa, act)
}

// checkInvalidAndReauth: a refused field names the field and the reason; each outcome of the
// password check has its status, and a wrong password is reauth_failed and clears no cookie.
func checkInvalidAndReauth(t *testing.T, b *bed, fa *fakeAuth, act *fakeActions) {
	t.Helper()
	act.answer = ActionAnswer{Code: ActInvalid, Field: "port", Reason: "range"}
	r := b.do(post("/api/settings/save", ownOrigin), "password=secret-password-1&port=0")
	if r.status != 400 || string(r.body) != `{"code":"invalid","key":"error.setting_invalid","field":"port","reason":"range"}` {
		t.Errorf("invalid: %d %s", r.status, r.body)
	}
	// the body is written without an encoder: a field or a reason that has not a code's form
	// (what a faulty daemon side could hand over) is left out, never written as it is
	act.answer = ActionAnswer{Code: ActInvalid, Field: `po"rt`, Reason: "ra\nge\"}"}
	r = b.do(post("/api/settings/save", ownOrigin), "password=secret-password-1&port=0")
	var inv struct{ Code, Key, Field, Reason string }
	if err := json.Unmarshal(r.body, &inv); err != nil || r.status != 400 || inv.Code != "invalid" || inv.Field != "" || inv.Reason != "" {
		t.Errorf("invalid with a field that is no code: %d %s (%v)", r.status, r.body, err)
	}
	act.confirm, act.answer = true, ActionAnswer{Body: 1}
	for result, want := range map[string]int{LoginFailed: 401, LoginLocked: 429, LoginBusy: 429, LoginNoLogin: 503, LoginNoSession: 401} {
		fa.confirmAnswer = LoginAnswer{Result: result, Retry: time.Second}
		r := b.do(post("/api/settings/reset", ownOrigin), "password=secret-password-1")
		var e apiError
		_ = json.Unmarshal(r.body, &e)
		if r.status != want || bytes.Contains(r.body, []byte("secret")) {
			t.Errorf("%s: %d %s", result, r.status, r.body)
		}
		if result == LoginFailed && e.Code+r.header["set-cookie"] != "reauth_failed" {
			t.Errorf("a wrong password: %s %v", r.body, r.header)
		}
	}
}

// TestNoActionsIsNotFound: a build without actions answers 404 on the five routes.
func TestNoActionsIsNotFound(t *testing.T) {
	b, _ := authBed(t)
	for _, e := range routes() {
		if !strings.HasPrefix(e.path, "/api/settings") && !strings.HasPrefix(e.path, "/api/speed/r") && e.path != "/api/speed/stop" || e.path == "/api/speed/results" {
			continue
		}
		head := post(e.path, ownOrigin)
		if e.method == methodGet {
			head = "GET " + e.path + " HTTP/1.1\r\nHost: " + ownHost + "\r\n" + cookie(goodToken)
		}
		if r := b.do(head, bodyFor(e)); r.status != 404 {
			t.Errorf("%s: %d", e.path, r.status)
		}
	}
}

// TestSpeedTopicCarriesTheJob (RTWEB2-R3): the speed topic shows the running job, how many
// wait, what the page may do and the page's own job, from the record's members; a member in
// another form is left out.
func TestSpeedTopicCarriesTheJob(t *testing.T) {
	v := viewOf(t, `{"state":"ok","details":{"speed_state":"running","speed_job_id":12,"speed_waiting":1,"web_actions":"all","web_job_id":13,"web_job_state":"queued"}}`)
	want := `{"state":"running","job_id":12,"waiting":1,"actions":"all","web_job":{"id":13,"state":"queued"}}`
	if v[TopicSpeed] != want {
		t.Errorf("speed topic %s", v[TopicSpeed])
	}
	v = viewOf(t, `{"state":"ok","details":{"speed_state":"idle","speed_waiting":0,"web_actions":"<b>","web_job_id":"13","web_job_state":"Queued now"}}`)
	if v[TopicSpeed] != `{"state":"idle","waiting":0}` {
		t.Errorf("speed topic of members in another form: %s", v[TopicSpeed])
	}
}

func TestParseForm(t *testing.T) {
	names := []string{"password", "port", "server"}
	form, ok := parseForm([]byte("port=52+01&password=a%26b%3Dc&server="), names)
	if !ok || len(form) != 3 || string(form[0].value) != "52 01" || string(form[1].value) != "a&b=c" || form[2].name != "server" || len(form[2].value) != 0 {
		t.Fatalf("form %+v %v", form, ok)
	}
	many := strings.Repeat("&port=1", maxFormFields)
	for _, in := range []string{"", "&", "port", "=1", "port=1&", "port=1&&server=a", "port=1&port=2", "other=1", "port=%4", "port=a=b", many[1:]} {
		if _, ok := parseForm([]byte(in), names); ok {
			t.Errorf("%q taken", in)
		}
	}
}

// FuzzParseForm (attack 13): the parser never panics; what it takes has at most maxFormFields
// fields, each name of the list and once, no value longer than the body.
func FuzzParseForm(f *testing.F) {
	for _, s := range []string{"password=abc&port=5201", "port=5201%0a[web]", "password=%", "a=1&a=2", "port=1&server=192.0.2.1&password=x+y"} {
		f.Add([]byte(s))
	}
	names := []string{"password", "port", "server"}
	f.Fuzz(func(t *testing.T, body []byte) {
		form, ok := parseForm(body, names)
		if !ok {
			return
		}
		seen := map[string]bool{}
		for _, fd := range form {
			if seen[fd.name] || len(fd.value) > len(body) || (fd.name != "password" && fd.name != "port" && fd.name != "server") {
				t.Fatalf("%q gave %+v", body, form)
			}
			seen[fd.name] = true
		}
		if len(form) == 0 || len(form) > maxFormFields {
			t.Fatalf("%q gave %d fields", body, len(form))
		}
	})
}

// confirmCall is one call of Auth.Confirm.
type confirmCall struct {
	peer            netip.Addr
	token, password string
}
