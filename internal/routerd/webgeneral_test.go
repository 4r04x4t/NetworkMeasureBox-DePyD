//go:build !router

package routerd

import (
	"net"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"nmb/internal/web/lite"
)

// Package S-02w (verify B2): the general web server's part of the daemon body: a failed listen
// is tried again at a later tick, the audit lines of the settings area and the login's notice
// are written by the loop, a refused trusted list is said, the record carries the login's
// source, and the stop closes the server.

// fakeGeneral is a GeneralServer that only counts.
type fakeGeneral struct {
	served, closed atomic.Int64
	done           chan struct{}
}

func (f *fakeGeneral) Serve(ln net.Listener) error {
	f.served.Add(1)
	<-f.done
	return nil
}
func (f *fakeGeneral) Close()         { f.closed.Add(1); close(f.done) }
func (f *fakeGeneral) OpenConns() int { return 0 }

// noticeOnce is a LoginNotice that names the factory login on its first call only.
func noticeOnce() func(time.Duration) (string, string) {
	notices := 0
	return func(time.Duration) (string, string) {
		notices++
		if notices == 1 {
			return "web_default_login", "the factory login"
		}
		return "", ""
	}
}

func TestGeneralWebRetryAuditNoticeAndStop(t *testing.T) {
	b := newBed(t)
	webOn(b)
	var tries atomic.Int64
	l := &webListener{ch: make(chan net.Conn), done: make(chan struct{})}
	fake := &fakeGeneral{done: make(chan struct{})}
	var parts atomic.Pointer[GeneralParts]
	d := b.deps()
	d.Web = webDeps(t, func() (lite.Listener, error) {
		if tries.Add(1) == 1 {
			return nil, syscall.EADDRINUSE
		}
		return l, nil
	})
	d.Web.General = func(p GeneralParts) (GeneralServer, error) { parts.Store(&p); return fake, nil }
	d.Web.LoginState = func() string { return "default" }
	d.Web.LoginNotice = noticeOnce()
	d.Web.TrustRefused = "inline_comment"
	done := b.launch(d)
	b.waitCount(`"event":"web_listen_failed"`, 1)
	b.waitCount(`"event":"web_trusted_interfaces_refused"`, 1)
	for range int(webRetry/TickPeriod) + 1 {
		if err := b.clk.BlockUntilPending(1, waitLimit); err != nil {
			t.Fatal(err)
		}
		b.clk.Advance(TickPeriod)
	}
	b.waitCount(`"event":"web_listen_ok"`, 1)
	b.waitCount(`"event":"web_default_login"`, 1)
	if tries.Load() != 2 {
		t.Errorf("listen tried %d times, want 2", tries.Load())
	}
	out := b.recordWhere(func(out string) bool { return strings.Contains(out, `"web":"listening"`) })
	if !strings.Contains(out, `"web_login_source":"default"`) || strings.Contains(out, `"web_actions"`) {
		t.Errorf("the record: %s", out)
	}
	parts.Load().Audit("web_settings_changed", []string{"iperf_port", "iperf_duration"})
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	b.waitCount(`"event":"web_settings_changed"`, 1)
	b.waitCount(`iperf_port,iperf_duration`, 1)
	if fake.served.Load() != 1 || fake.closed.Load() != 1 {
		t.Fatalf("served %d, closed %d; want 1 and 1", fake.served.Load(), fake.closed.Load())
	}
}
