package routerd

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/statefile"
	"nmb/internal/web/lite"
)

// Package RT-WEB-2 through the whole daemon: its web server, the real login, the real runner
// with a stub engine, root's settings file and a stick folder of the test.

// webPost is one POST with the own Origin and a session; body "" sends none.
func webPost(path, token, body string) string {
	raw := "POST " + path + " HTTP/1.1\r\nHost: 127.0.0.1\r\nOrigin: http://127.0.0.1\r\nConnection: close\r\nCookie: " + lite.CookieName + "=" + token + "\r\n"
	if body != "" {
		raw += "Content-Type: application/x-www-form-urlencoded\r\nContent-Length: " + strconv.Itoa(len(body)) + "\r\n"
	}
	return raw + "\r\n" + body
}

// actionDaemon is a daemon with the runner, the web server on the real login and the page's
// settings in the bed's stick folder; it returns the listener and a session's token.
func actionDaemon(t *testing.T, eng *stubEngine, conf string) (*bed, *webListener, string, <-chan int) {
	t.Helper()
	b, l, token, done, _ := actionDaemonAt(t, eng, conf)
	return b, l, token, done
}

// actionDaemonAt is actionDaemon and the path of root's settings file, for a test that edits it
// while the daemon runs. The settings are read as nmbd reads them: through the one Reader.
func actionDaemonAt(t *testing.T, eng *stubEngine, conf string) (*bed, *webListener, string, <-chan int, string) {
	t.Helper()
	b := runBed(t, conf, eng, time.Hour)
	confDir := filepath.Join(t.TempDir(), "nmb")
	mkdirMode(t, confDir, 0o755)
	confPath := filepath.Join(confDir, speedconf.FileName)
	writeFile(t, confPath, conf, 0o644)
	stick := filepath.Join(t.TempDir(), "nmb")
	mkdirMode(t, stick, 0o700)
	file := WebSettings{Rule: statefile.FileRule{UID: b.uid, GID: statefile.AnyGroup, Mode: 0o600}, Limits: speedconf.WebLimits{MaxDuration: 15, MaxStreams: 4},
		Stick: func() (*statefile.Dir, error) {
			return statefile.OpenRoot("DATA", stick, statefile.DirRule{UID: b.uid, GID: statefile.AnyGroup, Mode: 0o700})
		}}
	b.speed.Config = speedconf.NewReader(speedconf.Source{Folder: confDir, Owner: b.uid}, file.Overlay()).Read
	l := &webListener{ch: make(chan net.Conn), done: make(chan struct{})}
	d := b.deps()
	d.Web = webDeps(t, func() (lite.Listener, error) { return l, nil })
	d.Web.Login, d.Web.Settings = realLogin(t, b.clk), file
	done := b.launch(d)
	b.waitCount(`"event":"web_listen_ok"`, 1)
	status, head, _ := webDo(t, l, loginRaw(secretPassword))
	if status != 204 {
		t.Fatalf("login: %d %s", status, head)
	}
	_, rest, _ := strings.Cut(head, lite.CookieName+"=")
	token, _, _ := strings.Cut(rest, ";")
	return b, l, token, done, confPath
}

const confWebOn = confOneServer + "[web]\nenabled = true\n"

// TestWebTestThroughTheDaemon (RTWEB2-R1, R3, R13, R16): a logged-in POST starts one job; the
// record shows the page's job and what the page may do, published without waiting for the third
// tick; a second start is refused; the page's stop cancels it; its row says trigger web; the log
// has one line for the start and one for the stop, and neither the password nor the token.
func TestWebTestThroughTheDaemon(t *testing.T) {
	eng := &stubEngine{block: true, start: make(chan struct{}, 1)}
	b, l, token, done := actionDaemon(t, eng, confWebOn)
	if status, _, _ := webDo(t, l, webPost("/api/speed/run", "", "")); status != 401 {
		t.Fatalf("a start without a session: %d", status)
	}
	status, _, body := webDo(t, l, webPost("/api/speed/run", token, ""))
	if status != 202 || body != `{"job_id":1,"queued":false}` {
		t.Fatalf("start: %d %s", status, body)
	}
	<-eng.start
	if status, _, body = webDo(t, l, webPost("/api/speed/run", token, "")); status != 409 || !strings.Contains(body, `"already_asked"`) {
		t.Fatalf("a second start: %d %s", status, body)
	}
	out := b.recordWith(`"web_job_state":"running"`)
	hasAll(t, "record", out, `"web_job_state":"running"`, `"web_job_id":1`, `"web_actions":"all"`, `"web_settings":"none"`, `"web_tests_started":1`, `"web_action_refused":1`)
	// while the page's test is not done the record is published at every tick, not every third
	// (brief D6): three ticks, three new records
	seq := func() float64 { v, _ := b.record().Record["seq"].(float64); return v }
	before := seq()
	for range publishEveryTicks {
		b.tick()
	}
	if got := seq() - before; got < publishEveryTicks {
		t.Errorf("%v records in %d ticks while the page's test runs", got, publishEveryTicks)
	}
	if status, _, body = webDo(t, l, webPost("/api/speed/stop", token, "")); status != 200 || body != `{"stopped":[1]}` {
		t.Fatalf("stop: %d %s", status, body)
	}
	b.eventually("the web job's row", func() bool {
		_, rows, _ := runResults(t, b)
		return strings.Contains(rows, `"trigger":"web"`) && strings.Contains(rows, `"reason_code":"cancelled"`)
	})
	out = b.recordWith(`"web_job_state":"done"`)
	hasAll(t, "record after the end", out, `"web_job_state":"done"`)
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	log := b.out.String()
	for _, want := range []string{`"event":"web_test_started"`, `"event":"web_test_stopped"`} {
		if strings.Count(log, want) != 1 {
			t.Errorf("%d lines %s", strings.Count(log, want), want)
		}
	}
	hasNone(t, log+out, secretPassword, token, token[:16])
}

// hasAll and hasNone: the text holds every wanted part, and none of the secrets.
func hasAll(t *testing.T, what, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("%s lacks %s: %s", what, w, text)
		}
	}
}

func hasNone(t *testing.T, text string, secrets ...string) {
	t.Helper()
	for _, secret := range secrets {
		if strings.Contains(text, secret) {
			t.Errorf("a secret or a personal value is in the log or the record: %q", secret)
		}
	}
}

// TestWebSaveThroughTheDaemon (RTWEB2-R7, R8, R9, R13, attacks 3, 5, 12): a save with the wrong
// password is 401 and counts as a failed login; with the right one the value is stored on the
// stick and is the daemon's effective setting at once; the record and the log name the change,
// and neither holds the password, the token or the server's address.
func TestWebSaveThroughTheDaemon(t *testing.T) {
	b, l, token, done := actionDaemon(t, &stubEngine{}, confWebOn)
	get := "GET /api/settings HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\nCookie: " + lite.CookieName + "=" + token + "\r\n\r\n"
	status, _, body := webDo(t, l, get)
	if status != 200 {
		t.Fatalf("settings: %d %s", status, body)
	}
	hasAll(t, "settings", body, `"field":"duration","value":"3","source":"file","min":3,"max":15`)
	b.clk.Advance(time.Second) // past the spacing of hashes
	status, head, body := webDo(t, l, webPost("/api/settings/save", token, "password=wrong-password-1&duration=9"))
	if status != 401 || strings.Contains(head, "Set-Cookie") {
		t.Fatalf("a save with a wrong password: %d %s %s", status, head, body)
	}
	hasAll(t, "the refusal", body, `"reauth_failed"`)
	if status, _, body = webDo(t, l, webPost("/api/settings/save", token, "password="+secretPassword+"&duration=9%0a[web]")); status != 400 {
		t.Fatalf("a value with a line break: %d %s", status, body)
	}
	b.clk.Advance(time.Second)
	status, _, body = webDo(t, l, webPost("/api/settings/save", token, "password="+secretPassword+"&duration=9&server=192.0.2.77"))
	if status != 200 {
		t.Fatalf("save: %d %s", status, body)
	}
	hasAll(t, "the save's answer", body, `"field":"duration","value":"9","source":"web"`, `"web_settings":"applied"`)
	if s := b.speed.Config(); s.Iperf.Duration != 9 || s.Iperf.TargetHost != "192.0.2.77" {
		t.Fatalf("the daemon's next settings read: %+v %+v", s.Iperf, s.Override)
	}
	out := b.recordWith(`"web_settings":"applied"`)
	hasAll(t, "record", out, `"web_settings":"applied"`, `"web_settings_changes":1`, `"web_login_failed":1`)
	b.waitCount(`"event":"web_settings_changed"`, 1)
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	log := b.out.String()
	hasAll(t, "the change's line", log, `"keys":"server,duration"`, `"duration":"9"`)
	hasNone(t, log+out, secretPassword, "wrong-password-1", token, token[:16], "192.0.2.77")
}

// TestNoStickRefusesSave (RTWEB2-R10, attack 11): without the stick a change is 503 before the
// password is asked for and root's values hold; a stick pulled between the check and the write,
// and a write that fails, are 503 too.
func TestNoStickRefusesSave(t *testing.T) {
	b := newActBed(t, actRootConf)
	b.mounted.Store(false)
	for name, ans := range map[string]lite.ActionAnswer{"save": b.save(actPassword, "duration", "7"), "reset": b.a.Reset(b.confirm(actPassword))} {
		if ans.Code != lite.ActNoStick {
			t.Errorf("%s without the stick: %+v", name, ans)
		}
	}
	if b.hashes.Load() != 0 {
		t.Errorf("%d hashes without the stick", b.hashes.Load())
	}
	if s := b.read(); s.Override.State != speedconf.OverrideNoStick || s.Iperf.Duration != 5 {
		t.Errorf("settings without the stick: %+v", s.Override)
	}
	b.mounted.Store(true)
	pulled := func() lite.LoginAnswer { b.mounted.Store(false); return lite.LoginAnswer{Result: lite.LoginOK} }
	if ans := b.a.Save([]lite.Field{{Name: "duration", Value: "7"}}, pulled); ans.Code != lite.ActNoStick || b.override() != "" {
		t.Errorf("a stick pulled before the write: %+v", ans)
	}
	b.mounted.Store(true)
	readOnly := func() lite.LoginAnswer {
		if err := os.Chmod(b.stick, 0o500); err != nil { // #nosec G302 -- the test's own folder, made unwritable
			t.Error(err)
		}
		return lite.LoginAnswer{Result: lite.LoginOK}
	}
	ans := b.a.Save([]lite.Field{{Name: "duration", Value: "7"}}, readOnly)
	if err := os.Chmod(b.stick, 0o700); err != nil { // #nosec G302 -- the test's own folder
		t.Fatal(err)
	}
	if ans.Code != lite.ActStoreFailed && ans.Code != lite.ActNoStick || b.override() != "" {
		t.Errorf("a write that fails: %+v, file %q", ans, b.override())
	}
	if s := b.read(); s.Iperf.Duration != 5 {
		t.Errorf("root's values do not hold: %d", s.Iperf.Duration)
	}
}
