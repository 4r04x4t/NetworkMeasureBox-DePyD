package routerd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/testbed/tier"
	"nmb/internal/web/lite"
	"nmb/internal/web/ui"
)

// webListener gives the daemon's web server in-memory connections from a LAN address.
type webListener struct {
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

type lanConn struct{ net.Conn }

type lanAddr struct{}

func (lanAddr) Network() string { return "tcp" }
func (lanAddr) String() string  { return "127.0.0.1:40000" }

func (lanConn) RemoteAddr() net.Addr { return lanAddr{} }

func (l *webListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, errors.New("closed")
	}
}
func (l *webListener) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *webListener) Addr() net.Addr { return lanAddr{} }

// webGet is one GET against the daemon's web server; it returns the status and the body.
func webGet(t *testing.T, l *webListener, target string) (int, string) {
	t.Helper()
	client, server := net.Pipe()
	defer func() { _ = client.Close() }()
	stop := context.AfterFunc(tier.RealDeadline(t, webClientLimit), func() { _ = client.Close() })
	defer stop()
	select {
	case l.ch <- lanConn{server}:
	case <-l.done:
		t.Fatal("the web listener is closed")
	}
	go func() {
		_, _ = io.WriteString(client, "GET "+target+" HTTP/1.1\r\nHost: 127.0.0.1\r\nAccept-Encoding: gzip\r\nConnection: close\r\n\r\n")
	}()
	br := bufio.NewReader(client)
	line, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("%s: no answer: %v", target, err)
	}
	status, _ := strconv.Atoi(strings.Fields(line)[1])
	rest, _ := io.ReadAll(br)
	_, body, _ := strings.Cut(string(rest), "\r\n\r\n")
	return status, body
}

// webClientLimit bounds one test client's exchange with the web server: an answer comes in
// milliseconds, so a mutation that keeps a connection open fails in seconds, not after waitLimit.
const webClientLimit = 10 * time.Second

func webDeps(t *testing.T, listen func() (lite.Listener, error)) WebDeps {
	t.Helper()
	if _, err := ui.Load(); err != nil {
		t.Fatal(err)
	}
	return WebDeps{UI: ui.Load, Listen: listen, Login: readyLogin{}}
}

// readyLogin stands for S-01r's login in the tests of serving: ready, and every request has a
// session (the login itself is tested in web_login_test.go with the real one).
type readyLogin struct{}

func (readyLogin) Ready() bool       { return true }
func (readyLogin) Check(string) bool { return true }
func (readyLogin) Login(netip.Addr, []byte) lite.LoginAnswer {
	return lite.LoginAnswer{Result: lite.LoginFailed}
}
func (readyLogin) Logout(string) {}
func (readyLogin) Confirm(netip.Addr, string, []byte) lite.LoginAnswer {
	return lite.LoginAnswer{Result: lite.LoginOK}
}
func (readyLogin) Stats() lite.AuthStats { return lite.AuthStats{} }

// webOn makes the bed's settings ask for the web port (the speed bed's file, or a read of its own).
func webOn(b *bed) {
	inner := b.speed.Config
	b.speed.Config = func() speedconf.Settings {
		var s speedconf.Settings
		if inner != nil {
			s = inner()
		}
		s.Web.Enabled = true
		return s
	}
}

// noAddress: a page of rows carries no address, no id of the box and nothing of a row's free texts.
func noAddress(t *testing.T, body string) {
	t.Helper()
	for _, leak := range []string{"client_ip", "server_ip", "bound_ip", "box_uid", "raw_json", "error", "\x1b"} {
		if strings.Contains(body, leak) {
			t.Errorf("the page of rows carries %q", leak)
		}
	}
}

// checkResultPages asks for the pages of the 70 seeded rows: newest first, paged, no address.
// Between two pages the bed's clock moves on by webResultsEvery (the gate's least time).
func checkResultPages(t *testing.T, b *bed, l *webListener) {
	t.Helper()
	next := func() {
		if err := b.clk.BlockUntilPending(1, waitLimit); err != nil {
			t.Fatal(err)
		}
		b.clk.Advance(webResultsEvery)
	}
	status, body := webGet(t, l, "/api/speed/results")
	var page lite.ResultPage
	if err := json.Unmarshal([]byte(body), &page); err != nil || status != 200 {
		t.Fatalf("results: %d %q %v", status, body, err)
	}
	if len(page.Rows) != 20 || page.Rows[0].ID != 70 || page.Rows[19].ID != 51 || !page.More || page.Rows[0].Server == "" {
		t.Fatalf("newest page: %d rows, first %+v, more %v", len(page.Rows), page.Rows[0], page.More)
	}
	noAddress(t, body)
	next()
	_, body = webGet(t, l, "/api/speed/results?before=51&limit=50")
	if err := json.Unmarshal([]byte(body), &page); err != nil || len(page.Rows) != 50 || page.Rows[0].ID != 50 || page.Rows[49].ID != 1 || page.More {
		t.Fatalf("older page: %d rows more %v (%v)", len(page.Rows), page.More, err)
	}
	next()
	if _, body = webGet(t, l, "/api/speed/results?before=1"); body != `{"rows":[],"more":false}` {
		t.Errorf("past the oldest row: %s", body)
	}
}

// RTWEB-R7, R11: the daemon serves its own record, outage list and speed rows over the web
// server: the rows newest first and paged, without any address, and the record says that the web
// port listens. The stop closes the server.
func TestWebServesTheDaemonsData(t *testing.T) {
	b := speedBed(t, 70, true)
	webOn(b)
	l := &webListener{ch: make(chan net.Conn), done: make(chan struct{})}
	d := b.deps()
	d.Web = webDeps(t, func() (lite.Listener, error) { return l, nil })
	done := b.launch(d)
	b.waitCount(`"event":"web_listen_ok"`, 1)

	checkResultPages(t, b, l)
	status, body := webGet(t, l, "/api/status")
	if status != 200 || !strings.Contains(body, `"sys":{"state":"ok"`) {
		t.Errorf("status: %d %s", status, body)
	}
	if status, body = webGet(t, l, "/api/outages"); status != 503 || !strings.Contains(body, "error.unavailable") {
		t.Errorf("outages without a probe: %d %s", status, body) // this bed measures nothing: no list, said so
	}
	if status, _ = webGet(t, l, "/"); status != 200 {
		t.Errorf("shell: %d", status)
	}
	out := b.recordWith(`"web":"listening"`)
	if !strings.Contains(out, `"web":"listening"`) || !strings.Contains(out, `"web_streams":0`) {
		t.Errorf("the record does not show the web server: %s", out)
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	select {
	case <-l.done:
	default:
		t.Error("the stop left the web listener open")
	}
}

// A web port that cannot be opened is one line and a member of the record; the daemon goes on
// measuring and tries again later.
func TestWebPortFailureDoesNotStopTheDaemon(t *testing.T) {
	b := newBed(t)
	webOn(b)
	var tries atomic.Int64
	l := &webListener{ch: make(chan net.Conn), done: make(chan struct{})}
	d := b.deps()
	d.Web = webDeps(t, func() (lite.Listener, error) {
		if tries.Add(1) == 1 {
			return nil, syscall.EADDRINUSE
		}
		return l, nil
	})
	done := b.launch(d)
	b.waitCount(`"event":"web_listen_failed"`, 1)
	b.waitCount(lastStartLine, 1)
	b.recordWhere(func(out string) bool { return !strings.Contains(out, `"web":"starting"`) })
	if code, out, _ := b.ask(true); code != ExitOK || !strings.Contains(out, `"state":"ok"`) || strings.Contains(out, `"web":"listening"`) {
		t.Fatalf("status with a closed web port: %d %s", code, out)
	}
	for range int(webRetry/TickPeriod) + 1 {
		if err := b.clk.BlockUntilPending(1, waitLimit); err != nil {
			t.Fatal(err)
		}
		b.clk.Advance(TickPeriod)
	}
	b.waitCount(`"event":"web_listen_ok"`, 1)
	if tries.Load() != 2 {
		t.Errorf("listen tried %d times", tries.Load())
	}
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// The outage list for the pages: the open outage first, then newest first, lost probes summed.
func TestWebOutagesOrder(t *testing.T) {
	p := OutagePage{Store: "usb"}
	if err := json.Unmarshal([]byte(`{"rows":[{"id":1,"start_ts":10,"end_ts":20,"duration_ms":10,"cause":"all_targets_lost","lost_timeout":3,"lost_unsendable":1},
		{"id":2,"start_ts":30,"end_ts":40,"duration_ms":10,"cause":"all_targets_lost","lost_timeout":5,"lost_unsendable":0,"end":"probe_stopped"}],
		"open":{"start_ts":50,"cause":"internet_lost_gateway_answers","lost_timeout":7,"lost_unsendable":2}}`), &p); err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(webOutages(p))
	want := `{"store":"usb","rows":[{"start_ts":50,"cause":"internet_lost_gateway_answers","lost":9},` +
		`{"id":2,"start_ts":30,"end_ts":40,"duration_ms":10,"cause":"all_targets_lost","end":"probe_stopped","lost":5},` +
		`{"id":1,"start_ts":10,"end_ts":20,"duration_ms":10,"cause":"all_targets_lost","lost":4}]}`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
