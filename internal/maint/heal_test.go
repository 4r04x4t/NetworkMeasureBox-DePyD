//go:build !router

package maint

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeHeal is the self-heal's machine.
type fakeHeal struct {
	files    map[string][]byte
	restored map[string][]byte
	failed   map[string]uint64
	nmbd     NmbdState
	rollErr  error
	rolls    int
}

func (f *fakeHeal) FailedSince(u string) (uint64, bool) { m, ok := f.failed[u]; return m, ok }
func (f *fakeHeal) Nmbd() NmbdState                     { return f.nmbd }
func (f *fakeHeal) Rollback() error                     { f.rolls++; return f.rollErr }
func (f *fakeHeal) ReadSetting(n string) ([]byte, error) {
	b, ok := f.files[n]
	if !ok {
		return nil, os.ErrNotExist
	}
	return b, nil
}
func (f *fakeHeal) RestoreSetting(n string, b []byte) error {
	f.restored[n], f.files[n] = b, b
	return nil
}

type memHeal struct {
	s    HealState
	good map[string][]byte
}

func (m *memHeal) LoadHeal() HealState              { return m.s }
func (m *memHeal) SaveHeal(s HealState) error       { m.s = s; return nil }
func (m *memHeal) LoadGood(n string) ([]byte, bool) { b, ok := m.good[n]; return b, ok }
func (m *memHeal) SaveGood(n string, b []byte) error {
	m.good[n] = append([]byte(nil), b...)
	return nil
}

// validKV: lines "a = 1" or "b = 2" only.
func validKV(_ string, b []byte) bool {
	return StrictKV(b, []string{"a", "b"}, func(_, v string) bool { return v == "1" || v == "2" })
}

func healBed() (*fakeSys, *fakeHeal, *memHeal, *Applier) {
	f, _, a := bed()
	h := &fakeHeal{files: map[string][]byte{"bot-settings.conf": []byte("a = 1\n")}, restored: map[string][]byte{},
		failed: map[string]uint64{}, nmbd: NmbdState{Active: "active"}}
	s := &memHeal{good: map[string][]byte{}}
	a.Heal = &Healer{Sys: h, Store: s, Valid: validKV}
	return f, h, s, a
}

func TestParseWantHeal(t *testing.T) {
	bad := []string{
		`{"id":"0123456789abcdef","action":"settings_restore"}`,
		`{"id":"0123456789abcdef","action":"settings_restore","file":"../nmb.conf"}`,
		`{"id":"0123456789abcdef","action":"settings_restore","file":"/etc/nmb/nmb.conf"}`,
		`{"id":"0123456789abcdef","action":"settings_restore","file":"web-login"}`,
		`{"id":"0123456789abcdef","action":"settings_restore","file":"bot-settings.conf","unit":"nmb-bot.service"}`,
		`{"id":"0123456789abcdef","action":"restart","unit":"nmb-bot.service","file":"bot-settings.conf"}`,
		`{"id":"0123456789abcdef","action":"auto_policy"}`,
		`{"id":"0123456789abcdef","action":"auto_policy","auto":{"on":true,"failures":1,"minutes":10}}`,
		`{"id":"0123456789abcdef","action":"auto_policy","auto":{"on":true,"failures":3,"minutes":1441}}`,
		`{"id":"0123456789abcdef","action":"auto_policy","auto":{"on":true,"failures":3,"minutes":10,"x":1}}`,
		`{"id":"0123456789abcdef","action":"audit","auto":{"on":false,"failures":3,"minutes":10}}`,
		`{"id":"0123456789abcdef","action":"audit","by":"auto"}`,
		`{"id":"0123456789abcdef","action":"audit","by":"root"}`,
		`{"id":"0123456789abcdef","action":"nmbd_rollback"}`,
	}
	for _, b := range bad {
		if _, err := ParseWant([]byte(b)); err == nil {
			t.Errorf("taken: %q", b)
		}
	}
	for _, b := range []string{
		`{"id":"0123456789abcdef","action":"settings_restore","file":"box-settings.conf","by":"bot"}`,
		`{"id":"0123456789abcdef","action":"auto_policy","auto":{"on":true,"failures":2,"minutes":5},"by":"web"}`,
		`{"id":"0123456789abcdef","action":"audit","by":"bot"}`,
	} {
		if _, err := ParseWant([]byte(b)); err != nil {
			t.Errorf("refused: %s", b)
		}
	}
}

// Tier 2: a good file is kept; a broken one is put back from it; a file that is fine or has no
// good copy is refused; every step is in the history.
func TestSettingsRestore(t *testing.T) {
	_, h, s, a := healBed()
	st := a.Run(nil)
	if string(s.good["bot-settings.conf"]) != "a = 1\n" || st.Heal == nil || st.Heal.Settings[0].State != SetOK || st.Heal.Settings[1].State != SetMissing {
		t.Fatalf("%+v %v", st.Heal, s.good)
	}
	st = a.Run([]byte(`{"id":"0123456789abcdef","action":"settings_restore","file":"bot-settings.conf"}`))
	if st.LastResult != "refused" || st.Reason != ReasonNotBroken {
		t.Fatalf("a good file restored: %+v", st)
	}
	h.files["bot-settings.conf"] = []byte("a = 1\nevil = 3\n")
	st = a.Run(nil)
	if st.Heal.Settings[0].State != SetBroken || string(s.good["bot-settings.conf"]) != "a = 1\n" {
		t.Fatalf("broken file kept as good: %+v %q", st.Heal.Settings, s.good["bot-settings.conf"])
	}
	checkBrokenRestored(t, h, a)
	h.files["box-settings.conf"] = []byte("")
	st = a.Run([]byte(`{"id":"2123456789abcdef","action":"settings_restore","file":"box-settings.conf"}`))
	if st.LastResult != "refused" || st.Reason != ReasonNoGood || len(h.restored) != 1 {
		t.Fatalf("restored without a good copy: %+v", st)
	}
}

// checkBrokenRestored: the bot's restore puts the good copy back and is in the history.
func checkBrokenRestored(t *testing.T, h *fakeHeal, a *Applier) {
	t.Helper()
	st := a.Run([]byte(`{"id":"1123456789abcdef","action":"settings_restore","file":"bot-settings.conf","by":"bot"}`))
	if st.LastResult != "done" || string(h.restored["bot-settings.conf"]) != "a = 1\n" || st.Heal.Settings[0].State != SetOK {
		t.Fatalf("%+v %q", st, h.restored)
	}
	last := st.Heal.History[len(st.Heal.History)-1]
	if last.Tier != 2 || last.By != ByBot || last.Result != "done" || last.Target != "bot-settings.conf" {
		t.Fatalf("history: %+v", st.Heal.History)
	}
}

// Without a healer the heal actions are refused, not done.
func TestHealActionsWithoutHealer(t *testing.T) {
	_, _, a := bed()
	st := a.Run([]byte(`{"id":"0123456789abcdef","action":"settings_restore","file":"bot-settings.conf"}`))
	if st.LastResult != "refused" || st.Heal != nil {
		t.Fatalf("%+v", st)
	}
}

// Tier 3: a crash loop with a previous binary rolls back once; without one it is noted once
// and not tried again until nmbd ran again; a merely stopped nmbd is left alone.
func TestTier3(t *testing.T) {
	_, h, _, a := healBed()
	h.nmbd = NmbdState{Active: "inactive"}
	a.Run(nil)
	if h.rolls != 0 {
		t.Fatal("rolled back a stopped nmbd")
	}
	h.nmbd = NmbdState{Active: "failed", Result: "start-limit-hit"}
	st := a.Run(nil)
	if h.rolls != 1 || st.Heal.Rollback != RollDone {
		t.Fatalf("%d %+v", h.rolls, st.Heal)
	}
	h.rollErr = ErrNoPrevious
	st = a.Run(nil)
	st = a.Run(nil)
	if h.rolls != 2 || st.Heal.Rollback != RollNoPrevious {
		t.Fatalf("tried again without a previous: %d %+v", h.rolls, st.Heal)
	}
	h.nmbd = NmbdState{Active: "active"}
	a.Run(nil)
	h.nmbd, h.rollErr = NmbdState{Active: "failed", NRestarts: 5, Result: "exit-code"}, nil
	if a.Run(nil); h.rolls != 3 {
		t.Fatalf("a later crash loop was not handled: %d", h.rolls)
	}
	if (NmbdState{Active: "failed", Result: "exit-code", NRestarts: 1}).CrashLoop() {
		t.Fatal("one failure is a crash loop")
	}
}

// Automatic tier 1: off by default; on, a unit is restarted after N distinct failures within M
// minutes, the same failure mark counts once, and at most maxAutoPerDay restarts a day.
func TestAutoRestart(t *testing.T) {
	f, h, s, a := healBed()
	for i := range 5 {
		h.failed["nmb-bot.service"] = uint64(100 + i)
		a.Run(nil)
	}
	if len(f.restarts) != 0 {
		t.Fatalf("restarted while off: %v", f.restarts)
	}
	s.s.Fails = nil
	delete(h.failed, "nmb-bot.service")
	a.Run([]byte(`{"id":"0123456789abcdef","action":"auto_policy","auto":{"on":true,"failures":3,"minutes":10}}`))
	h.failed["nmb-bot.service"] = 500
	a.Run(nil)
	a.Run(nil) // the same failure again
	if len(f.restarts) != 0 {
		t.Fatalf("one failure counted twice: %v", f.restarts)
	}
	h.failed["nmb-bot.service"] = 501
	a.Run(nil)
	f.later = 11 * 60 // the first two failures leave the 10-minute window
	h.failed["nmb-bot.service"] = 502
	if a.Run(nil); len(f.restarts) != 0 {
		t.Fatalf("old failures counted: %v", f.restarts)
	}
	h.failed["nmb-bot.service"] = 503
	a.Run(nil)
	h.failed["nmb-bot.service"] = 504
	st := a.Run(nil)
	if len(f.restarts) != 1 || f.restarts[0] != "nmb-bot.service" {
		t.Fatalf("restarts %v", f.restarts)
	}
	last := st.Heal.History[len(st.Heal.History)-1]
	if last.By != ByAuto || last.Tier != 1 || last.Result != "done" {
		t.Fatalf("history %+v", last)
	}
	for i := range 3 * maxAutoPerDay * 3 {
		h.failed["nmb-bot.service"] = uint64(1000 + i)
		a.Run(nil)
	}
	if len(f.restarts) != maxAutoPerDay {
		t.Fatalf("daily limit: %d restarts", len(f.restarts))
	}
	if len(s.s.History) > historyMax {
		t.Fatalf("history not bounded: %d", len(s.s.History))
	}
}

func TestStrictKV(t *testing.T) {
	ok := func(_, v string) bool { return v == "1" }
	for in, want := range map[string]bool{"a = 1\n": true, "a = 1\nb = 1\n": true, "": false, "a = 1": false, "a = 1\na = 1\n": false,
		"a = 2\n": false, "c = 1\n": false, "a=1\n": false, "\n": false, "a = 1\n\n": false, strings.Repeat("a", settingMax+1): false} {
		if StrictKV([]byte(in), []string{"a", "b"}, ok) != want {
			t.Errorf("%q: want %v", in, want)
		}
	}
}

func FuzzStrictKV(f *testing.F) {
	f.Add([]byte("a = 1\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if StrictKV(b, []string{"a"}, func(_, v string) bool { return v == "1" }) {
			if string(b) != "a = 1\n" {
				t.Fatalf("taken: %q", b)
			}
		}
	})
}

func TestParseNmbdExecDir(t *testing.T) {
	n := ParseNmbd([]byte("ActiveState=failed\nResult=start-limit-hit\nNRestarts=7\n"))
	if !n.CrashLoop() || n.NRestarts != 7 {
		t.Fatalf("%+v", n)
	}
	if n = ParseNmbd([]byte("ActiveState=$(x)\nResult=\nNRestarts=-1\n")); n.Active != "unknown" || n.Result != "unknown" || n.NRestarts != 0 {
		t.Fatalf("%+v", n)
	}
	line := "ExecStart={ path=/usr/bin/nmbd ; argv[]=/usr/bin/nmbd --daemon ; ignore_errors=no }"
	if ExecDir(line) != "/usr/bin" || ExecDir(strings.ReplaceAll(line, "/usr/bin", "/opt")) != "" ||
		ExecDir("ExecStart={ path=/usr/bin/nmbdx ; }") != "" {
		t.Fatal("exec dir")
	}
}

// The file side of tier 2 in a folder of the test: a link is never read or replaced through,
// a name outside the list is refused, a restore replaces the file.
func TestSettingFiles(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "bot-settings.conf")); err != nil {
		t.Fatal(err)
	}
	if _, err := readSettingIn(dir, "bot-settings.conf"); err == nil {
		t.Fatal("read through a link")
	}
	if _, err := readSettingIn(dir, "../secret"); err == nil {
		t.Fatal("read a name outside the list")
	}
	if err := restoreSettingIn(dir, "web-login", []byte("a = 1\n")); err == nil {
		t.Fatal("wrote a name outside the list")
	}
	if _, err := readSettingIn(dir, "box-settings.conf"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
	if err := restoreSettingIn(dir, "bot-settings.conf", []byte("a = 1\n")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(outside); string(b) != "x" { // #nosec G304 -- a test fixture path (the test's temp folder or a repository file)
		t.Fatal("wrote through the link")
	}
	b, err := readSettingIn(dir, "bot-settings.conf")
	if err != nil || string(b) != "a = 1\n" {
		t.Fatalf("%q %v", b, err)
	}
	if fi, _ := os.Lstat(filepath.Join(dir, "bot-settings.conf")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
}

// swapPrevious refuses a missing, a linked or a group-writable previous binary (as any user:
// the success needs root and runs in the sandbox harness).
func TestSwapPreviousRefusals(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, binName), []byte("new"), 0o755); err != nil { // #nosec G306 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
	if err := swapPrevious(dir); !errors.Is(err, ErrNoPrevious) {
		t.Fatalf("no previous: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, prevName), []byte("old"), 0o775); err != nil { // #nosec G306 -- the mode the code under test expects of a fixture
		t.Fatal(err)
	}
	_ = os.Chmod(filepath.Join(dir, prevName), 0o775) // #nosec G302 -- the mode the code under test expects of a fixture
	if err := swapPrevious(dir); !errors.Is(err, ErrNoPrevious) {
		t.Fatalf("group-writable previous: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, binName)); string(b) != "new" { // #nosec G304 -- a test fixture path (the test's temp folder or a repository file)
		t.Fatal("binary changed on a refusal")
	}
}
