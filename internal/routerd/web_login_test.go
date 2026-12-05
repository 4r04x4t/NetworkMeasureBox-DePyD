package routerd

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/testbed/tier"
	"nmb/internal/web/lite"
	"nmb/internal/web/login"
	"nmb/internal/web/ui"
)

// Package S-01r in the daemon: the entry conditions of the RT-WEB-1 verifier (every record
// carries the web member, starting before startWeb, internal when the UI or the server cannot
// be made) and the real login behind the daemon's server, with no secret in a line or a record.

// TestRecordBeforeStartWebSaysStarting (E1): while startWeb has not made the server (its UI
// loader is held), a record says web: starting.
func TestRecordBeforeStartWebSaysStarting(t *testing.T) {
	b := newBed(t)
	webOn(b)
	held, release := make(chan struct{}), make(chan struct{})
	l := &webListener{ch: make(chan net.Conn), done: make(chan struct{})}
	d := b.deps()
	d.Web = webDeps(t, func() (lite.Listener, error) { return l, nil })
	d.Web.UI = func() (*ui.UI, error) { close(held); <-release; return ui.Load() }
	done := b.launch(d)
	<-held
	_, out, _ := b.ask(true)
	if !strings.Contains(out, `"web":"starting"`) {
		t.Errorf("record before startWeb: %s", out)
	}
	close(release)
	b.waitCount(`"event":"web_listen_ok"`, 1)
	if out = b.recordWith(`"web":"listening"`); !strings.Contains(out, `"web":"listening"`) {
		t.Errorf("record after startWeb: %s", out)
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// TestUILoadFailureIsInternal and TestLiteNewFailureIsInternal (E2): with web enabled and a
// ready login, a UI that cannot be loaded, or a server lite.New refuses (here: a UI loader that
// returns no UI), show web: internal, and Listen is never called.
func TestUILoadFailureIsInternal(t *testing.T) {
	webInternal(t, func() (*ui.UI, error) { return nil, errors.New("broken build") })
}

func TestLiteNewFailureIsInternal(t *testing.T) {
	webInternal(t, func() (*ui.UI, error) { return nil, nil })
}

func webInternal(t *testing.T, load func() (*ui.UI, error)) {
	t.Helper()
	b := newBed(t)
	webOn(b)
	d := b.deps()
	called := false
	d.Web = webDeps(t, func() (lite.Listener, error) { called = true; return nil, errors.New("must not be called") })
	d.Web.UI = load
	done := b.launch(d)
	b.waitCount(lastStartLine, 1)
	if out := b.recordWith(`"web":"internal"`); !strings.Contains(out, `"web":"internal"`) {
		t.Errorf("record: %s", out)
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK || called {
		t.Fatalf("exit %d, Listen called %v", code, called)
	}
}

const secretPassword = "Sup3r-secret-pw"

// realLogin is internal/web/login on a file of the test's own user.
func realLogin(t *testing.T, clk clock.Clock) *login.Login {
	t.Helper()
	path := filepath.Join(t.TempDir(), "web-login")
	own := login.Owner{UID: os.Getuid(), GID: os.Getgid()}
	var n byte
	random := func(p []byte) error {
		n++
		for i := range p {
			p[i] = n ^ byte(i)
		}
		return nil
	}
	h, err := login.NewHash([]byte(secretPassword), 10000, random)
	if err != nil {
		t.Fatal(err)
	}
	if err := login.WriteFile(path, h.Format(), own); err != nil {
		t.Fatal(err)
	}
	l, err := login.New(login.Config{Clock: clk, Path: path, Owner: own, Random: random})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// webDo sends one raw request to the daemon's web server and returns the status, the header
// block and the body.
func webDo(t *testing.T, l *webListener, raw string) (int, string, string) {
	t.Helper()
	client, server := net.Pipe()
	defer func() { _ = client.Close() }()
	stop := context.AfterFunc(tier.RealDeadline(t, webClientLimit), func() { _ = client.Close() })
	defer stop()
	l.ch <- lanConn{server}
	go func() { _, _ = io.WriteString(client, raw) }()
	all, _ := io.ReadAll(bufio.NewReader(client))
	head, body, _ := strings.Cut(string(all), "\r\n\r\n")
	line, _, _ := strings.Cut(head, "\r\n")
	f := strings.Fields(line)
	if len(f) < 2 {
		t.Fatalf("answer %q", all)
	}
	status, _ := strconv.Atoi(f[1])
	return status, head, body
}

func loginRaw(pw string) string {
	body := "password=" + pw
	return "POST /api/login HTTP/1.1\r\nHost: 127.0.0.1\r\nOrigin: http://127.0.0.1\r\nContent-Type: application/x-www-form-urlencoded\r\nConnection: close\r\nContent-Length: " +
		strconv.Itoa(len(body)) + "\r\n\r\n" + body
}

// TestReadyOpensPort (R10): with web enabled and a login whose file is valid, the port opens
// and the record says listening.
func TestReadyOpensPort(t *testing.T) {
	b := newBed(t)
	webOn(b)
	l := &webListener{ch: make(chan net.Conn), done: make(chan struct{})}
	d := b.deps()
	d.Web = webDeps(t, func() (lite.Listener, error) { return l, nil })
	d.Web.Login = realLogin(t, b.clk)
	done := b.launch(d)
	b.waitCount(`"event":"web_listen_ok"`, 1)
	if out := b.recordWith(`"web":"listening"`); !strings.Contains(out, `"web":"listening"`) {
		t.Errorf("record: %s", out)
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// TestNoSecretInLogOrRecord (R9, also R10 end to end): with the real login the port
// opens; a page needs the session; a wrong and a right login are counted in the record; neither
// the password nor the token is in any line of the log or in the record.
func TestNoSecretInLogOrRecord(t *testing.T) {
	b := newBed(t)
	webOn(b)
	l := &webListener{ch: make(chan net.Conn), done: make(chan struct{})}
	d := b.deps()
	d.Web = webDeps(t, func() (lite.Listener, error) { return l, nil })
	lg := realLogin(t, b.clk)
	d.Web.Login = lg
	done := b.launch(d)
	b.waitCount(`"event":"web_listen_ok"`, 1)
	if status, _ := webGet(t, l, "/api/status"); status != 401 {
		t.Fatalf("status without a session: %d", status)
	}
	if status, _, _ := webDo(t, l, loginRaw("wrong-password-1")); status != 401 {
		t.Fatalf("wrong password: %d", status)
	}
	b.clk.Advance(time.Second) // past the spacing of hashes
	status, head, _ := webDo(t, l, loginRaw(secretPassword))
	if status != 204 {
		t.Fatalf("login: %d %s", status, head)
	}
	_, rest, _ := strings.Cut(head, lite.CookieName+"=")
	token, _, _ := strings.Cut(rest, ";")
	got, _, body := webDo(t, l, "GET /api/status HTTP/1.1\r\nHost: 127.0.0.1\r\nCookie: "+lite.CookieName+"="+token+"\r\nConnection: close\r\n\r\n")
	if got != 200 || !strings.Contains(body, "topics") {
		t.Fatalf("status with the session: %d %q", got, body)
	}
	out := b.recordWith(`"web_login_ok"`)
	for _, want := range []string{`"web_login_ok":1`, `"web_login_failed":1`, `"web_sessions":1`, `"web_login_ms":`} {
		if !strings.Contains(out, want) {
			t.Errorf("record lacks %s: %s", want, out)
		}
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	for _, secret := range []string{secretPassword, "wrong-password-1", token, token[:16]} {
		if strings.Contains(b.out.String(), secret) || strings.Contains(out, secret) {
			t.Errorf("a secret is in the log or the record: %q", secret)
		}
	}
}

// TestBadLoginFileLogsReasonOnly: a refused login file is one warning with its reason code.
func TestBadLoginFileLogsReasonOnly(t *testing.T) {
	b := newBed(t)
	webOn(b)
	d := b.deps()
	d.Web = webDeps(t, func() (lite.Listener, error) { return nil, errors.New("must not be called") })
	lg, err := login.New(login.Config{Clock: b.clk, Path: filepath.Join(t.TempDir(), "none"), Owner: login.Owner{}, Random: func([]byte) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	d.Web.Login = lg
	done := b.launch(d)
	b.waitCount(`"event":"web_refused_no_login"`, 1)
	if !strings.Contains(b.out.String(), `"reason":"missing"`) {
		t.Errorf("no reason code: %s", b.out.String())
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// recordWith asks for the record until it has text. A record with fresh figures comes every
// publishEveryTicks ticks, and the ticker drops ticks the loop has not taken yet, so the clock
// moves a tick at a time until one is published.
func (b *bed) recordWith(text string) string {
	b.t.Helper()
	return b.recordWhere(func(out string) bool { return strings.Contains(out, text) })
}

// recordWhere is recordWith for any test of the record: it asks tick by tick until ok holds
// (the record is republished on a tick, so one ask right after an action can see the old one).
func (b *bed) recordWhere(ok func(string) bool) string {
	b.t.Helper()
	var out string
	for range 10 * publishEveryTicks {
		if _, out, _ = b.ask(true); ok(out) {
			return out
		}
		if err := b.clk.BlockUntilPending(1, waitLimit); err != nil {
			b.t.Fatal(err)
		}
		b.clk.Advance(TickPeriod)
	}
	return out
}
