//go:build nmbprobe && !router

package fulld

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/routerd"
	"nmb/internal/testbed/tier"
	"nmb/internal/web/lite"
)

// Package S-02w end to end: the full profile's daemon (the routerd body as fulld wires it, on
// the bed's folders) serves the general web server on a loopback port: the factory login
// admin/admin must be changed before anything else, then status.get, speed.results,
// events.list, the stream and jobs.get answer; the router's lite routes are gone; the record
// carries web and web_login_source.

// webClient talks to the daemon's port as a browser would, with the session cookie and the
// CSRF token of the last login.
type webClient struct {
	t    *testing.T
	base string
	c    *http.Client
	csrf string
}

func (w *webClient) do(method, path, body string) (int, map[string]any) {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, w.base+path, strings.NewReader(body))
	if err != nil {
		w.t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if w.csrf != "" && method == http.MethodPost {
		req.Header.Set("X-NMB-CSRF", w.csrf)
	}
	resp, err := w.c.Do(req)
	if err != nil {
		w.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		w.t.Fatal(err)
	}
	var doc map[string]any
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		if err := json.Unmarshal(raw, &doc); err != nil {
			w.t.Fatalf("%s %s: no JSON object: %v: %q", method, path, err, raw)
		}
	}
	return resp.StatusCode, doc
}

// want asks and checks the status code; it gives the JSON body.
func (w *webClient) want(method, path, body string, status int) map[string]any {
	w.t.Helper()
	got, doc := w.do(method, path, body)
	if got != status {
		w.t.Fatalf("%s %s: %d %v, want %d", method, path, got, doc, status)
	}
	return doc
}

// webBed is the full bed with [web] enabled and the port on a free loopback port.
func webBed(t *testing.T) (*fullBed, <-chan int, *webClient) {
	t.Helper()
	b := newFullBed(t)
	conf := filepath.Join(b.p.ConfFolder, "nmb.conf")
	if err := os.WriteFile(conf, []byte("[web]\nenabled = true\n"), 0o644); err != nil { // #nosec G306 -- the settings file is world-readable
		t.Fatal(err)
	}
	addr := make(chan string, 4)
	base := b.deps
	launchDeps := func() routerd.Deps {
		d := base()
		d.Web = b.p.Web(b.clk) // the login on the bed's clock, so its one-check-a-second spacing is stepped
		d.Web.Listen = func() (lite.Listener, error) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err == nil {
				addr <- ln.Addr().String()
			}
			return ln, err
		}
		return d
	}
	done := b.launchWith(launchDeps)
	var at string
	select {
	case at = <-addr:
	case <-tier.RealDeadline(t, time.Minute).Done():
		t.Fatalf("the web port never opened (stdout %s)", b.out.String())
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return b, done, &webClient{t: t, base: "http://" + at, c: &http.Client{Jar: jar, Timeout: 30 * time.Second}}
}

func TestS02wGeneralWebEndToEnd(t *testing.T) {
	b, done, w := webBed(t)
	w.want(http.MethodGet, "/api/health", "", http.StatusOK)
	b.recordWhen("the factory login as the login's source", func(_ any, _ []string, d map[string]any) bool {
		return d["web_login_source"] == WebLoginDefault
	})
	notices := func() int { return strings.Count(b.out.String(), `"event":"`+NoticeDefaultLogin+`"`) }
	for tick := 0; notices() == 0 && tick < 3; tick++ {
		b.advance(routerd.TickPeriod, 10*time.Millisecond)
	}
	b.advance(3*routerd.TickPeriod, 10*time.Millisecond) // more ticks within the hour: no second line
	if n := notices(); n != 1 {
		t.Fatalf("%d lines %s while the factory login is active, want 1 within the hour", n, NoticeDefaultLogin)
	}
	w.want(http.MethodGet, "/api/status", "", http.StatusUnauthorized)
	login := w.want(http.MethodPost, "/api/auth/login", `{"username":"admin","password":"admin"}`, http.StatusOK)
	if login["must_change_password"] != true {
		t.Fatalf("the factory login does not have to be changed: %v", login)
	}
	w.csrf, _ = login["csrf"].(string)
	if code, _ := w.do(http.MethodGet, "/api/status", ""); code == http.StatusOK {
		t.Fatal("status.get answers a session that must change its password")
	}
	b.advance(2*time.Second, 10*time.Millisecond) // the login rate: one password check a second
	changed := w.want(http.MethodPost, "/api/system/credentials",
		`{"current_password":"admin","username":"admin","password":"a-new-pass-phrase-42"}`, http.StatusOK)
	if c, ok := changed["csrf"].(string); ok {
		w.csrf = c
	}
	if _, err := os.Stat(b.p.OwnWebLogin()); err != nil {
		t.Fatalf("no own login file after the change: %v", err)
	}
	checkAreas(t, w)
	checkConfig(t, b, w)
	checkLiteGone(t, w)
	_, _, details := b.recordWhen("web listening and the login's source own", func(_ any, _ []string, d map[string]any) bool {
		return d["web"] == "listening" && d["web_login_source"] == WebLoginOwn
	})
	if _, ok := details["web_actions"]; ok {
		t.Errorf("the record has the lite page's web_actions: %v", details)
	}
	if code := b.halt(done); code != routerd.ExitOK {
		t.Fatalf("exit %d (stderr %s)", code, b.errOut.String())
	}
}

// checkAreas: status.get, speed.results, events.list, jobs.get and the stream answer the owner.
func checkAreas(t *testing.T, w *webClient) {
	t.Helper()
	st := w.want(http.MethodGet, "/api/status", "", http.StatusOK)
	if _, ok := st["line"].(map[string]any); !ok {
		t.Errorf("status.get without the line: %v", st)
	}
	res := w.want(http.MethodGet, "/api/speed/results", "", http.StatusOK)
	if _, ok := res["results"].([]any); !ok {
		t.Errorf("speed.results without results: %v", res)
	}
	ev := w.want(http.MethodGet, "/api/events", "", http.StatusOK)
	if _, ok := ev["events"].([]any); !ok {
		t.Errorf("events.list without events: %v", ev)
	}
	w.want(http.MethodGet, "/api/jobs/speed-999", "", http.StatusNotFound)
	checkStream(t, w)
}

// checkStream reads the stream until the status topic's first event.
func checkStream(t *testing.T, w *webClient) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.base+"/api/stream?topics=status,speed", nil)
	if err != nil {
		t.Fatal(err)
	}
	c := *w.c
	c.Timeout = 0
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("stream: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if sc.Text() == "event: status" {
			return
		}
	}
	t.Fatalf("the stream ended without a status event: %v", sc.Err())
}

// checkConfig: config.get answers; config.set needs the password again (a wrong one changes
// nothing), saves the web value, config.get then shows it, and the audit line names the key only.
func checkConfig(t *testing.T, b *fullBed, w *webClient) {
	t.Helper()
	w.want(http.MethodGet, "/api/config", "", http.StatusOK)
	b.advance(2*time.Second, 10*time.Millisecond) // the login's spacing of password checks
	if code, doc := w.do(http.MethodPost, "/api/config", `{"iperf_port":6123,"current_password":"not-the-pass-phrase"}`); code == http.StatusOK {
		t.Fatalf("config.set with a wrong password: %d %v", code, doc)
	}
	if _, err := os.Stat(filepath.Join(b.p.StateRoot, folderName, speedconf.OverrideFile)); err == nil {
		t.Fatal("a refused config.set wrote the override")
	}
	b.advance(11*time.Second, 10*time.Millisecond) // the area's gap and the login's spacing
	set := w.want(http.MethodPost, "/api/config", `{"iperf_port":6123,"current_password":"a-new-pass-phrase-42"}`, http.StatusOK)
	if keys, _ := set["saved_keys"].([]any); len(keys) != 1 || keys[0] != "iperf_port" {
		t.Fatalf("config.set: %v", set)
	}
	got, _ := json.Marshal(w.want(http.MethodGet, "/api/config", "", http.StatusOK))
	if !strings.Contains(string(got), "6123") {
		t.Fatalf("config.get after the save: %s", got)
	}
	b.advance(routerd.TickPeriod, 10*time.Millisecond)
	b.waitFor("the audit line", func() bool { return strings.Contains(b.out.String(), `"event":"web_settings_changed"`) })
	if strings.Contains(b.out.String(), "6123") {
		t.Fatal("the audit line carries the value")
	}
}

// checkLiteGone: the router's lite routes are not served by the full build, and no settings
// route exists until S-02d; the export routes are not built yet (R-02: S-09's).
func checkLiteGone(t *testing.T, w *webClient) {
	t.Helper()
	for _, r := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/settings", ""}, {http.MethodPost, "/api/settings/save", `{}`},
		{http.MethodPost, "/api/settings/reset", `{}`}, {http.MethodPost, "/api/login", `{"password":"x"}`},
		{http.MethodGet, "/api/session", ""}, {http.MethodGet, "/api/outages", ""},
		{http.MethodPost, "/api/speed/run", `{}`}, {http.MethodPost, "/api/speed/stop", `{}`},
		{http.MethodGet, "/export/ping.csv", ""},
	} {
		if code, doc := w.do(r.method, r.path, r.body); code != http.StatusNotFound {
			t.Errorf("%s %s: %d %v, want 404", r.method, r.path, code, doc)
		}
	}
}
