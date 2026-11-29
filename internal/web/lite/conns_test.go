package lite

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"runtime"
	"strings"
	"testing"
	"time"

	"nmb/internal/testbed/tier"
)

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	hung := tier.RealDeadline(t, 30*time.Second)
	for !ok() {
		select {
		case <-hung.Done():
			t.Fatalf("timed out waiting for %s", what)
		default:
			runtime.Gosched()
		}
	}
}

// stepClear advances the clock by one step shorter than writeTimeout, taken only once at most
// one timer is pending (the stream's ticker, made before its first write timer) or done()
// holds. A write timer armed after the check is armed at the clock's instant and outlasts the
// step; one heartbeat-long step could fire a write timer whose stop had not run yet and close
// the stream (gate INT-2e: TestStreamSendsChangesOnly read EOF).
func (b *bed) stepClear(t *testing.T, d time.Duration, done func() bool) {
	t.Helper()
	waitFor(t, "no write timer pending", func() bool { return b.clk.Pending() <= 1 || done() })
	for i := 0; i < 100 && !done(); i++ {
		runtime.Gosched()
	}
	if done() {
		return
	}
	waitFor(t, "no write timer pending", func() bool { return b.clk.Pending() <= 1 || done() })
	b.clk.Advance(min(d, writeTimeout-time.Second))
}

// Resource bounds: connections over the bound get a short 503; an idle connection is closed by
// the timer.
func TestConnectionBoundAndIdleTimer(t *testing.T) {
	b := newBed(t, func(c *Config) { c.MaxConns = 2 })
	first, second := b.dial("127.0.0.1:1"), b.dial("127.0.0.1:1")
	waitFor(t, "two connections", func() bool { n, _ := b.srv.Conns(); return n == 2 })
	third := b.dial("127.0.0.1:1")
	if r := readResponse(t, bufio.NewReader(third), false); r.status != 503 || r.header["retry-after"] != "2" {
		t.Errorf("third connection: %d %v", r.status, r.header)
	}
	if b.noticed(NoticeBusy) != 1 {
		t.Errorf("busy counted %d", b.noticed(NoticeBusy))
	}
	_, _ = io.WriteString(second, "GET / HT") // half a request, then silence
	// The step must find both idle timers pending and nothing else: the 503's write timer is
	// stopped before the third connection is closed (read to its end), and each handle goroutine
	// arms its idle timer only after the connection is counted, so "two connections" alone let
	// one step land with the busy write timer and one idle timer pending, the other connection
	// then never timed out (gate INT-2 head4, run A).
	if _, err := io.ReadAll(third); err != nil {
		t.Errorf("third connection: %v", err)
	}
	if err := b.clk.BlockUntilPending(2, 0); err != nil {
		t.Fatal(err)
	}
	if n := b.clk.Pending(); n != 2 {
		t.Fatalf("%d timers pending before the idle step, want the two idle timers", n)
	}
	b.clk.Advance(idleTimeout + time.Second)
	for _, c := range []net.Conn{first, second} {
		if buf, err := io.ReadAll(c); err != nil || len(buf) != 0 {
			t.Errorf("idle connection: %q %v", buf, err)
		}
	}
	waitFor(t, "no connection", func() bool { n, _ := b.srv.Conns(); return n == 0 })
}

// A panic in a source ends that connection only, is counted, and the server goes on.
func TestPanicIsContained(t *testing.T) {
	b := newBed(t, nil)
	b.results = func(int64, int) (ResultPage, error) { panic("boom") }
	c := b.dial("127.0.0.1:40005")
	_, _ = io.WriteString(c, "GET /api/speed/results HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n")
	if buf, _ := io.ReadAll(c); strings.Contains(string(buf), "boom") {
		t.Errorf("the panic text reached the client: %q", buf)
	}
	waitFor(t, "the panic to be counted", func() bool { return b.noticed(NoticePanic) == 1 })
	if r := b.get("/api/status"); r.status != 200 {
		t.Errorf("after a panic: %d", r.status)
	}
}

// Every error key the server can answer with has a text in the catalog.
func TestErrorKeysHaveTexts(t *testing.T) {
	raw, err := shared.ReadFile("testdata/i18n_en.json")
	if err != nil {
		t.Fatal(err)
	}
	var texts map[string]string
	if err := json.Unmarshal(raw, &texts); err != nil {
		t.Fatal(err)
	}
	for _, key := range ErrorKeys() {
		if texts[key] == "" {
			t.Errorf("no text for %s", key)
		}
	}
}
