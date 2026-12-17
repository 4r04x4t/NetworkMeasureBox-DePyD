package svclog

import (
	"bytes"
	"encoding/json"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	obslog "nmb/internal/obs/log"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/reserved"
)

func TestMain(m *testing.M) { host.Main(m) }

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func open(t *testing.T, trace bool) (*Svc, *fake.FakeClock, *syncBuf, string) {
	t.Helper()
	clk := fake.New(time.Unix(1700000000, 0), nil)
	out := &syncBuf{}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil { // #nosec G302 -- the test's own folder (umask 002 on the Pi)
		t.Fatal(err)
	}
	s, err := Open(obslog.CompAdblock(), Options{Clock: clk, Out: out, RunDir: dir, Trace: trace})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, clk, out, dir
}

// A raised level ends by itself; nothing below the level reaches the stream before or after.
func TestAutoRevert(t *testing.T) {
	s, clk, out, _ := open(t, false)
	if st := s.State(); st.Level != "info" || st.Configured != "info" {
		t.Fatalf("%+v", st)
	}
	if _, err := s.Set("debug", 2, 60, "owner"); err != nil {
		t.Fatal(err)
	}
	s.Debugf("shown %d", 2)
	if st := s.State(); st.Level != "debug" || st.UntilTS == 0 {
		t.Fatalf("%+v", st)
	}
	clk.Advance(2*time.Minute + time.Second)
	for i := 0; s.State().Level != "info"; i++ { // the restore runs on its own goroutine
		if i > 1e7 {
			t.Fatalf("not restored: %+v", s.State())
		}
		runtime.Gosched()
	}
	s.Debugf("hidden %d", 3)
	text := out.String()
	if strings.Contains(text, "hidden") {
		t.Fatalf("%s", text)
	}
	if pg, _ := s.Tail("", "", 0, nil); !strings.Contains(fmtPage(pg), "shown 2") {
		t.Fatalf("ring: %s", fmtPage(pg))
	}
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line[strings.Index(line, "{"):]), &m); err != nil || m["comp"] != "adblock" {
			t.Fatalf("not a structured line: %q %v", line, err)
		}
	}
}

func TestSetBounds(t *testing.T) {
	s, _, _, _ := open(t, false)
	for _, c := range []struct {
		level   string
		minutes int
		max     int
		by      string
		want    error
	}{
		{"debug", 61, 60, "owner", ErrMinutes},
		{"debug", -1, 60, "owner", ErrMinutes},
		{"debug", 1441, 1440, "owner", ErrMinutes},
		{"basic_format", 5, 60, "owner", ErrLevel},
		{"", 5, 60, "owner", ErrLevel},
		{"crit", 5, 60, "owner", ErrLevel},
		{"trace", 5, 60, "owner", ErrTrace},
		{"debug", 5, 60, "someone", ErrBy},
	} {
		if _, err := s.Set(c.level, c.minutes, c.max, c.by); err != c.want {
			t.Errorf("%+v: %v", c, err)
		}
	}
	if st := s.State(); st.Level != "info" {
		t.Fatalf("a refused call changed the level: %+v", st)
	}
	st, err := s.Set("warn", 30, 60, "cli")
	if err != nil || st.Level != "warn" {
		t.Fatalf("%+v %v", st, err)
	}
	if st, err = s.Set("", 0, 60, "owner"); err != nil || st.Level != "info" || st.UntilTS != 0 {
		t.Fatalf("reset: %+v %v", st, err)
	}
}

func TestTraceAllowed(t *testing.T) {
	s, _, _, _ := open(t, true)
	if st, err := s.Set("trace", 5, 60, "owner"); err != nil || st.Level != "trace" {
		t.Fatalf("%+v %v", st, err)
	}
}

// A raised level survives a restart of the service in the same boot (level.json in its run folder).
func TestSurvivesRestart(t *testing.T) {
	clk := fake.New(time.Unix(1700000000, 0), nil)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil { // #nosec G302 -- the test's own folder
		t.Fatal(err)
	}
	a, err := Open(obslog.CompVpn(), Options{Clock: clk, Out: &syncBuf{}, RunDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Set("debug", 10, 60, "owner"); err != nil {
		t.Fatal(err)
	}
	a.Close()
	b, err := Open(obslog.CompVpn(), Options{Clock: clk, Out: &syncBuf{}, RunDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if st := b.State(); st.Level != "debug" {
		t.Fatalf("level lost: %+v", st)
	}
}

// Secret shapes never reach the stream, at any level.
func TestNoSecrets(t *testing.T) {
	s, _, out, _ := open(t, false)
	if _, err := s.Set("debug", 5, 60, "owner"); err != nil {
		t.Fatal(err)
	}
	s.Debugf("key -----BEGIN PRIVATE KEY-----\nMIIBVAIBADANBgkqhkiG9w0BAQEFAASCAT4wggE6AgEAAkEA\n-----END PRIVATE KEY-----")
	if strings.Contains(out.String(), "MIIBVAIBADANBgkqhkiG9w0BAQEFAASCAT4wggE6AgEAAkEA") {
		t.Fatalf("secret in the log: %s", out.String())
	}
}

// Redaction is done when a line is written: a known secret never appears in any tail, at any
// level, whatever the filter.
func TestTailNeverHoldsSecrets(t *testing.T) {
	s, _, _, _ := open(t, true)
	if _, err := s.Set("trace", 5, 60, "owner"); err != nil {
		t.Fatal(err)
	}
	secrets := []string{
		"123456789:AAHdqTcvCH1vGWJxfSeofSAs0K5PALDsawX",    // a Telegram bot token
		"MIIBVAIBADANBgkqhkiG9w0BAQEFAASCAT4wggE6AgEAAkEA", // key material
		reserved.MAC(1, 2, 3),                              // a MAC address
	}
	s.Logf("token %s", secrets[0])
	s.Debugf("key -----BEGIN PRIVATE KEY-----\n%s\n-----END PRIVATE KEY-----", secrets[1])
	s.Logf("station %s joined", secrets[2])
	s.Logf("plain line")
	for _, lv := range []string{"", "all", "trace", "debug", "info"} {
		for _, q := range []string{"", "token", "key", "station", "AAHd", "aa:bb"} {
			pg, code := s.Tail(lv, q, 0, nil)
			if code != "" {
				t.Fatalf("%s %q: %s", lv, q, code)
			}
			b, _ := json.Marshal(pg)
			if sec := firstIn(string(b), secrets); sec != "" {
				t.Fatalf("secret %q in the tail (%s %q): %s", sec, lv, q, b)
			}
		}
	}
	pg, _ := s.Tail("info", "plain", 0, nil)
	if len(pg.Records) != 1 {
		t.Fatalf("the ring lost a plain line: %+v", pg)
	}
	if _, code := s.Tail("loud", "", 0, nil); code != "invalid" {
		t.Fatal(code)
	}
	if _, code := s.Tail("", "a\x01", 0, nil); code != "invalid" {
		t.Fatal(code)
	}
	var none *Svc
	if _, code := none.Tail("", "", 0, nil); code != "unsupported" {
		t.Fatal(code)
	}
}

func fmtPage(p *obslog.Page) string { b, _ := json.Marshal(p); return string(b) }

// firstIn is the first of subs that text holds, or "".
func firstIn(text string, subs []string) string {
	for _, sub := range subs {
		if strings.Contains(text, sub) {
			return sub
		}
	}
	return ""
}

// LOGFIX item 4: a service's lines carry the boot id and the time since boot (before: no boot
// source, every line "boot":"00000000","mono":0,"clock":"unsynced"). The fixture stands for the
// copies the unit binds into the run folder.
func TestLinesCarryTheBoot(t *testing.T) {
	dir := t.TempDir()
	id := reserved.BootID(7)
	if err := os.WriteFile(dir+"/boot_id", []byte(id+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/uptime", []byte("4242.00 1.00\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := &syncBuf{}
	s, err := Open(obslog.CompAdblock(), Options{Out: out, BootDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	s.Logf("hello")
	s.Close() // the sync point: Close drains the writer before it returns
	text := strings.TrimSpace(out.String())
	lines := strings.Split(text, "\n")
	for _, l := range lines {
		var line struct {
			Boot  string `json:"boot"`
			Mono  int64  `json:"mono"`
			Clock string `json:"clock"`
		}
		if err := json.Unmarshal([]byte(l), &line); err != nil {
			t.Fatalf("%v: %q", err, l)
		}
		if line.Boot != id[:8] || line.Mono < 4242000 || line.Clock != "" {
			t.Fatalf("line %q", l)
		}
	}
	if !strings.Contains(text, `"msg":"hello"`) {
		t.Fatalf("no hello line: %q", text)
	}
}

func TestPurge(t *testing.T) {
	s, _, _, _ := open(t, false)
	s.Logf("one line")
	pg, _ := s.Tail("", "", 0, nil)
	if len(pg.Records) == 0 {
		t.Fatal("expected line before purge")
	}
	cleared, code := s.Purge("")
	if code != "" || len(cleared) == 0 || cleared[0].Count == 0 {
		t.Fatalf("purge: code=%q cleared=%+v", code, cleared)
	}
	pg, _ = s.Tail("", "", 0, nil)
	if len(pg.Records) != 0 {
		t.Fatalf("records remained after purge: %+v", pg.Records)
	}
	var none *Svc
	if _, code := none.Purge(""); code != "unsupported" {
		t.Fatalf("nil purge code=%q", code)
	}
}
