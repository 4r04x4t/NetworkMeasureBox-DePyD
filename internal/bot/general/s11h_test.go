//go:build !router

package general

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/bot/bottest"
	"nmb/internal/bot/secret"
	"nmb/internal/bot/watch"
	"nmb/internal/statefile"
)

// S-11h: --set-secret with lines that name no token keeps the stored token and every key the
// input does not name; a key the input names is replaced; without a stored file the token is
// checkFirstAndChange: without a stored file the token is required; with it the first set and a
// change are taken.
func checkFirstAndChange(t *testing.T, set func(string) int, errOut *bytes.Buffer) {
	t.Helper()
	if code := set("chat_ids = 4242\n"); code != 1 || !strings.Contains(errOut.String(), "no_token") {
		t.Fatalf("no stored file, no token: %d %q", code, errOut.String())
	}
	if code := set(bottest.SecretFile("chat_ids = 4242", "language = de")); code != 0 {
		t.Fatalf("first: %d %s", code, errOut.String())
	}
	if code := set("chat_ids = 4242, 4243\nname = Keller\n"); code != 0 {
		t.Fatalf("change: %d %s", code, errOut.String())
	}
}

// required; a stored file that is not as it must be is not merged.
func TestSetSecretKeepsToken(t *testing.T) {
	uid := uint32(os.Getuid()) // #nosec G115 -- a uid fits
	gid := uint32(os.Getgid()) // #nosec G115 -- a gid fits
	owner := secret.Owner{UID: uid, GID: gid}
	path := filepath.Join(privateDir(t), "bot-secret")
	ok := func() error { return nil }
	var out, errOut bytes.Buffer
	set := func(text string) int {
		return SetSecret(SecretInput{In: strings.NewReader(text)}, owner, path, ok, &out, &errOut)
	}
	checkFirstAndChange(t, set, &errOut)
	s, why := secret.Read(path, owner)
	if why != "" || !s.Token.Set() || len(s.ChatIDs) != 2 || s.Language != "de" || s.Name != "Keller" {
		t.Fatalf("merged: %+v %s", s, why)
	}
	s.Token.Wipe()
	for _, bad := range []string{"chat_ids = 4242, 4242\n", "language\n"} { // a bad value, a line without =
		if code := set(bad); code != 1 {
			t.Fatalf("%q taken", bad)
		}
	}
	if err := os.Chmod(path, 0o640); err != nil { // #nosec G302 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
	if code := set("name = X\n"); code != 1 || !strings.Contains(errOut.String(), "mode") {
		t.Fatalf("a readable stored file merged: %d %q", code, errOut.String())
	}
	if leak := bottest.Leak(out.String() + errOut.String()); leak != "" {
		t.Fatalf("output holds %q", leak)
	}
}

func TestMergeSecret(t *testing.T) {
	stored := []byte(bottest.SecretFile("chat_ids = 1", "notify_speed = none"))
	got, why := MergeSecret(stored, []byte("notify_speed = failed\n"))
	if why != "" || strings.Count(string(got), "notify_speed") != 1 || !strings.Contains(string(got), "notify_speed = failed") ||
		!strings.Contains(string(got), "chat_ids = 1") {
		t.Fatalf("%q %s", got, why)
	}
	if _, why := MergeSecret(stored, []byte("colour = red\n")); why != secret.ReasonUnknownKey {
		t.Fatalf("unknown key: %s", why)
	}
	if _, why := MergeSecret(nil, []byte(strings.Repeat("name = x\n", 100))); why == "" {
		t.Fatal("oversized merge taken")
	}
}

// S-11h: the chats' languages survive a restart, only listed chats and known codes are kept,
// and a broken file is an empty table.
func TestLangFile(t *testing.T) {
	uid := uint32(os.Getuid()) // #nosec G115 -- a uid fits
	root := privateDir(t)
	if err := os.Mkdir(filepath.Join(root, "nmb-bot"), 0o700); err != nil {
		t.Fatal(err)
	}
	mk := func() *LangFile {
		return &LangFile{Root: root, RootRule: statefile.DirRule{UID: uid, GID: statefile.AnyGroup}, Name: "nmb-bot",
			Rule: statefile.DirRule{UID: uid, GID: statefile.AnyGroup, Mode: 0o700},
			File: statefile.FileRule{UID: uid, GID: statefile.AnyGroup, Mode: 0o600}, Owners: []int64{bottest.ChatA}}
	}
	f := mk()
	f.Load()
	if _, ok := f.Get(bottest.ChatA); ok {
		t.Fatal("a language without a file")
	}
	if err := f.Set(bottest.ChatA, "hu"); err != nil {
		t.Fatal(err)
	}
	if f.Set(bottest.ChatB, "hu") == nil || f.Set(bottest.ChatA, "xx") == nil {
		t.Fatal("a stranger's or an unknown language kept")
	}
	g := mk()
	g.Load()
	if l, ok := g.Get(bottest.ChatA); !ok || l != "hu" {
		t.Fatalf("after a restart: %q %v", l, ok)
	}
	st, err := os.Stat(filepath.Join(root, "nmb-bot", LangFileName))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("file %v %v", st, err)
	}
	if err := os.WriteFile(filepath.Join(root, "nmb-bot", LangFileName), []byte("4242 hu\n4243 de\nx y\n4242\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := mk()
	h.Load()
	if _, ok := h.Get(bottest.ChatB); ok {
		t.Fatal("an unlisted chat read")
	}
	if l, _ := h.Get(bottest.ChatA); l != "hu" {
		t.Fatalf("listed chat: %q", l)
	}
}

// own is a scripted command side for the gate.
type own struct {
	active bool
	rows   []watch.SpeedResult
}

func (o *own) TestActive() bool { return o.active }
func (o *own) OwnResult(status string, down, up *int64) bool {
	for _, r := range o.rows {
		if r.Status == status && eq(r.Down, down) && eq(r.Up, up) {
			return true
		}
	}
	return false
}

func eq(a, b *int64) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

func val(v int64) *int64 { return &v }

// S-11h: no second alert for a test started from a chat: the alert engine (the real watcher)
// sees no event for the chat's result, while it runs or after; a scheduled result passes.
func TestSpeedGate(t *testing.T) {
	o := &own{}
	g := &speedGate{own: o}
	w := watch.New(secret.NotifyAll)
	see := func(r *watch.SpeedResult) int {
		s := watch.Snapshot{Pid: 1, Starts: 1, Line: "up", ClockSynced: true, Speed: r}
		g.filter(&s)
		return len(w.Observe(s))
	}
	first := &watch.SpeedResult{Status: "ok", TS: val(1), Down: val(10)}
	if n := see(first); n != 0 {
		t.Fatalf("baseline: %d", n)
	}
	o.active = true
	mine := &watch.SpeedResult{Status: "ok", TS: val(2), Down: val(20), Up: val(5)}
	if n := see(mine); n != 0 {
		t.Fatalf("while the chat's test runs: %d", n)
	}
	o.active, o.rows = false, []watch.SpeedResult{*mine}
	for range 3 {
		if n := see(mine); n != 0 {
			t.Fatalf("the chat's result told: %d", n)
		}
	}
	o.rows = nil // forgotten by the command side: still held by its key
	if n := see(mine); n != 0 {
		t.Fatalf("held result told later: %d", n)
	}
	sched := &watch.SpeedResult{Status: "ok", TS: val(3), Down: val(30)}
	if n := see(sched); n != 1 {
		t.Fatalf("a scheduled result: %d events", n)
	}
}

// S-11h: the daily summary is due at the set hour, not before, once a day, and only with a
// synchronised clock; a start after the hour does not send that day's.
func TestSummaryHour(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 12, 3, h, m, 0, 0, time.UTC) }
	if startDay(at(8, 59), 9) != "" || startDay(at(9, 0), 9) != "2026-12-03" {
		t.Fatal("start day")
	}
	sent := startDay(at(8, 0), 9)
	for _, tc := range []struct {
		t      time.Time
		synced bool
		want   bool
	}{
		{at(8, 59), true, false}, {at(9, 0), false, false}, {at(9, 0), true, true}, {at(23, 59), true, true},
	} {
		if got := due(tc.t, 9, sent, tc.synced); got != tc.want {
			t.Errorf("%v synced %v: %v", tc.t, tc.synced, got)
		}
	}
	if due(at(10, 0), 9, "2026-12-03", true) || !due(at(10, 0).Add(24*time.Hour), 9, "2026-12-03", true) {
		t.Error("once a day")
	}
	if !due(at(0, 0), 0, "", true) {
		t.Error("hour 0")
	}
}

// privateDir is a new folder of the test with mode 0700 whatever the umask (a folder writable by
// the group is refused by the checks, as on the box).
func privateDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil { // #nosec G302 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
	return dir
}
