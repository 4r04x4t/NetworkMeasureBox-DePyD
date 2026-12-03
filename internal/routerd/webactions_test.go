package routerd

import (
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed/budget"
	"nmb/internal/speed/runner"
	"nmb/internal/speedstore"
	"nmb/internal/statefile"
	"nmb/internal/status"
	tclock "nmb/internal/testbed/clock"
	"nmb/internal/web/lite"
)

// Package RT-WEB-2: the daemon's side of the web page's actions, on the actions themselves (no
// loop runs in these tests: an action that needed the loop would never answer, R15) with root's
// settings file and the data stick's folder in folders of the test.

const (
	actRootConf = "[web]\nenabled = true\n[iperf]\ntarget_host = 192.0.2.10\nduration = 5\n"
	actPassword = "Sup3r-secret-pw"
	actServer   = "192.0.2.77"
)

// fakeRun is the runner of the action tests: jobs by id with a state the test sets.
type fakeRun struct {
	mu      sync.Mutex
	next    int64
	state   map[int64]string
	submits []budget.Origin
	stops   []int64
	err     error
	hold    chan struct{} // when set: the first SubmitFrom waits for it
	entered chan struct{}
	held    atomic.Bool
}

func (f *fakeRun) SubmitFrom(o budget.Origin) (int64, bool, error) {
	if f.hold != nil && f.held.CompareAndSwap(false, true) {
		f.entered <- struct{}{}
		<-f.hold
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.submits = append(f.submits, o)
	if f.err != nil {
		return 0, false, f.err
	}
	f.next++
	f.state[f.next] = "running"
	return f.next, false, nil
}

func (f *fakeRun) Job(id int64) (runner.JobView, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.state[id]
	return runner.JobView{ID: id, State: s}, ok
}

func (f *fakeRun) Stop(id int64) []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stops = append(f.stops, id)
	if s := f.state[id]; s == "running" || s == "queued" {
		f.state[id] = "done"
		return []int64{id}
	}
	return nil
}

func (f *fakeRun) set(id int64, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state[id] = state
}

func (f *fakeRun) submitted() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.submits)
}

// actBed is the actions on a fake clock with a real settings file and a real stick folder.
type actBed struct {
	t       *testing.T
	clk     *tclock.FakeClock
	conf    string // root's settings folder
	stick   string // the data stick's folder
	mounted atomic.Bool
	opens   atomic.Int64 // how often the stick was asked for
	reads   atomic.Int64 // how often the settings were read
	hashes  atomic.Int64 // how often the password was checked
	run     *fakeRun
	file    WebSettings
	reader  *speedconf.Reader // the daemon's own reader of the two files (cmd/nmbd routerSpeed)
	a       *webActions
}

func newActBed(t *testing.T, rootConf string) *actBed {
	t.Helper()
	b := &actBed{t: t, clk: tclock.New(testStart(), nil), conf: filepath.Join(t.TempDir(), "nmb"), stick: filepath.Join(t.TempDir(), "nmb"),
		run: &fakeRun{state: map[int64]string{}}}
	mkdirMode(t, b.conf, 0o755)
	mkdirMode(t, b.stick, 0o700)
	writeFile(t, filepath.Join(b.conf, speedconf.FileName), rootConf, 0o644)
	b.mounted.Store(true)
	uid := ownUID()
	b.file = WebSettings{Rule: statefile.FileRule{UID: uid, GID: statefile.AnyGroup, Mode: 0o600},
		Limits: speedconf.WebLimits{MaxDuration: 15, MaxStreams: 4},
		Stick: func() (*statefile.Dir, error) {
			b.opens.Add(1)
			if !b.mounted.Load() {
				return nil, speedstore.ErrNotMounted
			}
			return statefile.OpenRoot("DATA", b.stick, statefile.DirRule{UID: uid, GID: statefile.AnyGroup, Mode: 0o700})
		}}
	b.reader = speedconf.NewReader(speedconf.Source{Folder: b.conf, Owner: uid}, b.file.Overlay())
	b.a = newWebActions(b.clk, b.read, b.file, b.run)
	return b
}

// read is the daemon's settings read, as nmbd wires it: the one Reader of root's file with the
// override over it. Every call looks at both files.
func (b *actBed) read() speedconf.Settings {
	b.reads.Add(1)
	return b.reader.Read()
}

// rootConf writes root's settings file.
func (b *actBed) rootConf(text string) {
	b.t.Helper()
	writeFile(b.t, filepath.Join(b.conf, speedconf.FileName), text, 0o644)
}

// confirm is the password check of a request that sent pw.
func (b *actBed) confirm(pw string) lite.Confirm {
	return func() lite.LoginAnswer {
		b.hashes.Add(1)
		if pw != actPassword {
			return lite.LoginAnswer{Result: lite.LoginFailed}
		}
		return lite.LoginAnswer{Result: lite.LoginOK}
	}
}

func (b *actBed) save(pw string, pairs ...string) lite.ActionAnswer { return b.saveAs(0, pw, pairs...) }

// saveAs is a save of the session with that number; resetAs its reset.
func (b *actBed) saveAs(session uint64, pw string, pairs ...string) lite.ActionAnswer {
	var fields []lite.Field
	for i := 0; i+1 < len(pairs); i += 2 {
		fields = append(fields, lite.Field{Name: pairs[i], Value: pairs[i+1]})
	}
	return b.a.Do(lite.ActionRequest{Kind: lite.ActionSave, Session: session, Fields: fields, Confirm: b.confirm(pw)})
}

func (b *actBed) resetAs(session uint64, pw string) lite.ActionAnswer {
	return b.a.Do(lite.ActionRequest{Kind: lite.ActionReset, Session: session, Confirm: b.confirm(pw)})
}

// override is the override file's text ("" when there is none).
func (b *actBed) override() string {
	raw, err := os.ReadFile(filepath.Join(b.stick, speedconf.OverrideFile)) // #nosec G304 -- the test's own folder
	if err != nil {
		return ""
	}
	return string(raw)
}

// savedValues are the effective values of an accepted answer, by field.
func savedValues(t *testing.T, ans lite.ActionAnswer) map[string]speedconf.WebValue {
	t.Helper()
	body, ok := ans.Body.(settingsBody)
	if ans.Code != "" || ans.Login != nil || !ok {
		t.Fatalf("not an accepted settings answer: %+v", ans)
	}
	out := map[string]speedconf.WebValue{}
	for _, v := range body.Values {
		out[v.Field] = v
	}
	return out
}

// TestSaveNeedsPassword (RTWEB2-R9, attack 3): a change with a wrong password is refused with the
// login's answer and writes nothing; with the right one it is written, in the dialect, and the
// answer carries the effective values with their source. Reading the settings and starting a
// test never ask for the password.
func TestSaveNeedsPassword(t *testing.T) {
	b := newActBed(t, actRootConf)
	ans := b.save("wrong-password-1", "duration", "7")
	if ans.Login == nil || ans.Login.Result != lite.LoginFailed || b.override() != "" || b.hashes.Load() != 1 {
		t.Fatalf("a wrong password: %+v, file %q", ans, b.override())
	}
	v := savedValues(t, b.save(actPassword, "duration", "7", "server", actServer))
	if v["duration"].Value != "7" || v["duration"].Source != speedconf.SourceWeb || v["server"].Value != actServer || v["port"].Source != speedconf.SourceDefault {
		t.Errorf("values after the save: %+v", v)
	}
	if got, want := b.override(), "[iperf]\ntarget_host = "+actServer+"\nduration = 7\n"; got != want {
		t.Errorf("override file %q, want %q", got, want)
	}
	before := b.hashes.Load()
	if v := savedValues(t, b.a.Settings()); v["duration"].Value != "7" {
		t.Errorf("settings read: %+v", v)
	}
	if ans := b.a.Run(); ans.Code != "" || b.hashes.Load() != before {
		t.Errorf("a read or a start asked for the password: %+v", ans)
	}
}

// TestSaveRefusesEachBadValue (RTWEB2-R7, attack 6; KF-0242): each bad value is refused with its
// field and code, nothing is clamped, the password is not asked for and nothing is written.
func TestSaveRefusesEachBadValue(t *testing.T) {
	b := newActBed(t, actRootConf+"bidir = true\n")
	for _, c := range []struct{ field, value, code string }{
		{"duration", "2", "range"}, {"duration", "16", "range"}, {"duration", "60", "range"}, {"streams", "5", "range"}, {"streams", "0", "range"},
		{"port", "0", "range"}, {"port", "65536", "range"}, {"interval", "14", "range"}, {"interval", "10081", "range"},
		{"daily_cap", "-1", "range"}, {"daily_cap", "1e9", "range"}, {"schedule", "maybe", "type"}, {"direction", "sideways", "enum"},
		{"server", "speed.example.net", "name_not_resolved"}, {"server", "127.0.0.1", "address_refused"}, {"server", "0.0.0.0", "address_refused"},
		{"server", netip.AddrFrom4([4]byte{169, 254, 1, 1}).String(), "address_refused"}, {"server", "::1", "address_refused"},
		{"server", netip.AddrFrom16([16]byte{0: 0xfe, 1: 0x80, 15: 1}).String() + "%eth0", "type"},
		{"direction", "download", speedconf.CodeLockedByFile}, {"web.enabled", "true", speedconf.CodeUnknownField},
	} {
		ans := b.save(actPassword, c.field, c.value)
		if ans.Code != lite.ActInvalid || ans.Field != c.field || ans.Reason != c.code {
			t.Errorf("%s = %q: %+v, want invalid %s", c.field, c.value, ans, c.code)
		}
		b.clk.Advance(askWindow / askMost) // the limit of all requests is not this test's
	}
	if ans := b.save(actPassword); ans.Code != lite.ActBadForm {
		t.Errorf("a save without a field: %+v", ans)
	}
	if b.hashes.Load() != 0 || b.override() != "" {
		t.Fatalf("a refused value cost %d hashes, file %q", b.hashes.Load(), b.override())
	}
}

// TestSaveIsAllOrNothing (RTWEB2-R7; KF-0242): one bad field among good ones refuses the whole
// change: no good value of it is stored, in the file or in what the next reader sees. Python
// changed the settings in memory field by field before all were checked.
func TestSaveIsAllOrNothing(t *testing.T) {
	b := newActBed(t, actRootConf)
	savedValues(t, b.save(actPassword, "streams", "2"))
	b.clk.Advance(settingsGap)
	before := b.override()
	ans := b.save(actPassword, "duration", "9", "port", "5202", "interval", "5", "schedule", "true")
	if ans.Code != lite.ActInvalid || ans.Field != "interval" || b.override() != before {
		t.Fatalf("answer %+v, file %q", ans, b.override())
	}
	if s := b.read(); s.Iperf.Duration != 5 || s.Iperf.TargetPort != 5201 || s.Iperf.AutomatedEnabled || s.Iperf.Parallel != 2 {
		t.Errorf("a part of a refused change is in the settings: %+v", s.Iperf)
	}
	// a field that is not changed keeps its place: the earlier one stays in the file
	savedValues(t, b.save(actPassword, "duration", "9"))
	if got := b.override(); got != "[iperf]\nduration = 9\nparallel = 2\n" {
		t.Errorf("override %q", got)
	}
}

// TestActionRateLimits (RTWEB2-R6, attack 9): on the daemon's monotonic clock: 10 s between
// accepted changes and 12 in an hour; no test while one of the page is not done, 60 s after its
// end, 6 in an hour; one stop in 5 s. A refusal names the wait.
func TestActionRateLimits(t *testing.T) {
	b := newActBed(t, actRootConf)
	change := func() lite.ActionAnswer { return b.save(actPassword, "duration", "8") }
	savedValues(t, b.save(actPassword, "duration", "6"))
	if ans := change(); ans.Code != lite.ActRateLimited || ans.Retry != settingsGap {
		t.Fatalf("a second change at once: %+v", ans)
	}
	b.clk.Advance(settingsGap - time.Second)
	if ans := b.a.Reset(b.confirm(actPassword)); ans.Code != lite.ActRateLimited || ans.Retry != time.Second {
		t.Fatalf("a reset one second early: %+v", ans)
	}
	b.clk.Advance(time.Second)
	for i := 1; i < settingsPerHour; i++ {
		ans := b.save(actPassword, "streams", string(rune('1'+i%4)))
		if ans.Code != "" {
			t.Fatalf("change %d: %+v", i+1, ans)
		}
		b.clk.Advance(settingsGap)
	}
	if ans := b.save(actPassword, "port", "5202"); ans.Code != lite.ActRateLimited || ans.Retry <= settingsGap {
		t.Fatalf("the thirteenth change in an hour: %+v", ans)
	}
	b.clk.Advance(time.Hour)
	savedValues(t, b.save(actPassword, "port", "5202"))
	checkTestLimits(t, b)
}

// checkTestLimits is the tests' share of TestActionRateLimits.
func checkTestLimits(t *testing.T, b *actBed) {
	t.Helper()
	for i := range testsPerHour {
		if ans := b.a.Run(); ans.Code != "" || ans.Accepted != lite.ActAccepted {
			t.Fatalf("test %d: %+v", i+1, ans)
		}
		if ans := b.a.Run(); ans.Code != lite.ActAlreadyAsked {
			t.Fatalf("a second test while the first runs: %+v", ans)
		}
		b.run.set(int64(i+1), "done")
		if ans := b.a.Run(); ans.Code != lite.ActRateLimited || (ans.Retry != testGap && i < testsPerHour-1) {
			t.Fatalf("a test at once after the last one's end: %+v", ans)
		}
		b.clk.Advance(testGap)
	}
	if ans := b.a.Run(); ans.Code != lite.ActRateLimited || ans.Retry < 50*time.Minute {
		t.Fatalf("the seventh test in an hour: %+v", ans)
	}
	if n := b.run.submitted(); n != testsPerHour {
		t.Fatalf("%d jobs reached the runner", n)
	}
	if ans := b.a.Stop(); ans.Code != "" {
		t.Fatalf("stop: %+v", ans)
	}
	if ans := b.a.Stop(); ans.Code != lite.ActRateLimited || ans.Retry != stopGap {
		t.Fatalf("a second stop at once: %+v", ans)
	}
	b.clk.Advance(stopGap)
	if ans := b.a.Stop(); ans.Code != "" {
		t.Fatalf("stop after the gap: %+v", ans)
	}
}

// TestRefusedActionDoesNotHashOrWrite (RTWEB2-R6; fix round 2, findings 5 and 8): a request
// refused by a limit, as busy or by root's switch costs no hash and no write. Root's switch is
// checked before the action's own limit (brief D8), so a request must read root's file to be
// told "rate limited" or "already asked" by its own limit; the limit of all requests bounds how
// many do: of 600 refused requests in one instant the rest of one window's askMost reach the
// files, the others are refused before any file is looked at.
func TestRefusedActionDoesNotHashOrWrite(t *testing.T) {
	b := newActBed(t, actRootConf)
	savedValues(t, b.save(actPassword, "duration", "7"))
	if ans := b.a.Run(); ans.Code != "" {
		t.Fatalf("run: %+v", ans)
	}
	const left = askMost - 2 // the save and the run above are in the same window
	file, hashes, reads, opens := b.override(), b.hashes.Load(), b.reads.Load(), b.opens.Load()
	own := 0
	for i := range 200 {
		own += refusedRound(t, b, i)
	}
	if got := [3]int64{b.reads.Load() - reads, b.opens.Load() - opens, int64(own)}; got != [3]int64{left, left, left / 3} {
		t.Fatalf("600 refused requests: %v settings reads, stick opens and answers of the tests' own limit; want %d, %d, %d", got, left, left, left/3)
	}
	if got := []any{b.override(), b.hashes.Load(), b.run.submitted()}; !reflect.DeepEqual(got, []any{file, hashes, 1}) {
		t.Fatalf("600 refused requests: file, hashes, jobs: %v", got)
	}
	lines, dropped, _ := b.a.tick()
	if len(lines) != 2 || dropped != 0 {
		t.Errorf("the log got %d lines and %d dropped for 600 refused requests", len(lines), dropped)
	}
	if n := memberOf(b.a.members(), "web_action_refused"); n != int64(600) {
		t.Errorf("web_action_refused %v", n)
	}
}

// refusedRound is one save, one reset and one start that must all be refused; it returns 1 when
// the start was refused by the tests' own limit (it then read root's file).
func refusedRound(t *testing.T, b *actBed, i int) int {
	t.Helper()
	if ans := b.save(actPassword, "duration", "9"); ans.Code != lite.ActRateLimited {
		t.Fatalf("save %d: %+v", i, ans)
	}
	if ans := b.a.Reset(b.confirm(actPassword)); ans.Code != lite.ActRateLimited {
		t.Fatalf("reset %d: %+v", i, ans)
	}
	ans := b.a.Run()
	if ans.Code == lite.ActAlreadyAsked {
		return 1
	}
	if ans.Code != lite.ActRateLimited || ans.Retry != askWindow {
		t.Fatalf("run %d: %+v", i, ans)
	}
	return 0
}

func memberOf(ms []status.Member, name string) any {
	for _, m := range ms {
		if m.Name == name {
			return m.Value
		}
	}
	return nil
}

// TestActionsOffRefusesEverything (RTWEB2-R11, attack 8; brief D1): with actions = off, or a bad
// word, every action is refused and a valid override on the stick is not read; with test the
// tests run and the settings are refused; root closes the actions without a restart.
func TestActionsOffRefusesEverything(t *testing.T) {
	b := newActBed(t, actRootConf)
	savedValues(t, b.save(actPassword, "duration", "7"))
	b.clk.Advance(settingsGap)
	conf := filepath.Join(b.conf, speedconf.FileName)
	for _, word := range []string{"off", "everything"} {
		writeFile(t, conf, actRootConf+"[web]\nactions = "+word+"\n", 0o644)
		opens, hashes := b.opens.Load(), b.hashes.Load()
		for name, ans := range map[string]lite.ActionAnswer{"settings": b.a.Settings(), "save": b.save(actPassword, "duration", "9"),
			"reset": b.a.Reset(b.confirm(actPassword)), "run": b.a.Run(), "stop": b.a.as(1, lite.ActionStop)} { // a session has askMost requests
			if ans.Code != lite.ActActionsOff {
				t.Errorf("actions = %s, %s: %+v", word, name, ans)
			}
		}
		if s := b.read(); s.Iperf.Duration != 5 || s.Override.State != speedconf.OverrideOff || b.opens.Load() != opens || b.hashes.Load() != hashes {
			t.Errorf("actions = %s: duration %d override %+v, %d stick opens", word, s.Iperf.Duration, s.Override, b.opens.Load()-opens)
		}
		b.clk.Advance(settingsGap)
	}
	writeFile(t, conf, actRootConf+"[web]\nactions = test\n", 0o644)
	if ans := b.a.Run(); ans.Code != "" {
		t.Errorf("actions = test, run: %+v", ans)
	}
	for name, ans := range map[string]lite.ActionAnswer{"settings": b.a.Settings(), "save": b.save(actPassword, "duration", "9"), "reset": b.a.Reset(b.confirm(actPassword))} {
		if ans.Code != lite.ActActionsOff {
			t.Errorf("actions = test, %s: %+v", name, ans)
		}
	}
	if b.override() != "[iperf]\nduration = 7\n" {
		t.Errorf("the override changed: %q", b.override())
	}
}

// TestOverrideOnlyOnTheMountedStick (RTWEB2-R10, R12, attack 7): the one file the actions write
// is web-settings.conf in the stick's folder, with the rule's mode; a planted link, folder,
// second link or file over the size is refused whole by the read (root's values hold, the state
// says refused), and a reset or a change by the owner replaces a regular damaged one.
func TestOverrideOnlyOnTheMountedStick(t *testing.T) {
	b := newActBed(t, actRootConf)
	savedValues(t, b.save(actPassword, "duration", "7"))
	path := filepath.Join(b.stick, speedconf.OverrideFile)
	st, err := os.Stat(path)
	if names := entryNames(t, b.stick); err != nil || len(names) != 1 || st.Mode().Perm() != 0o600 || st.Size() > speedconf.MaxOverrideBytes {
		t.Fatalf("stick folder %v, file %v %v", names, st, err)
	}
	if names := entryNames(t, b.conf); len(names) != 1 || names[0] != speedconf.FileName {
		t.Errorf("root's folder was written: %v", names)
	}
	checkPlantedOverrides(t, b, path)
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "[iperf]\nduration = 9\nbogus = 1\n", 0o600)
	b.clk.Advance(settingsGap)
	if v := savedValues(t, b.save(actPassword, "streams", "2")); v["streams"].Source != speedconf.SourceWeb || v["duration"].Source != speedconf.SourceFile {
		t.Errorf("a change over a damaged override: %+v", v)
	}
	b.clk.Advance(settingsGap)
	if v := savedValues(t, b.a.Reset(b.confirm(actPassword))); v["streams"].Source != speedconf.SourceDefault || b.override() != "" {
		t.Errorf("after the reset: %+v, file %q", v, b.override())
	}
	b.clk.Advance(settingsGap)
	if ans := b.a.Reset(b.confirm(actPassword)); ans.Code != "" {
		t.Errorf("a reset with nothing to remove: %+v", ans)
	}
}

// checkPlantedOverrides plants each thing that is not the daemon's own regular file at the
// override's name and reads the settings.
func checkPlantedOverrides(t *testing.T, b *actBed, path string) {
	t.Helper()
	elsewhere := filepath.Join(t.TempDir(), "planted")
	writeFile(t, elsewhere, "[iperf]\nduration = 9\n", 0o600)
	plant := map[string]func() error{
		"a link":        func() error { return os.Symlink(elsewhere, path) },
		"a folder":      func() error { return os.Mkdir(path, 0o700) },
		"a second link": func() error { return os.Link(elsewhere, path) },
		"1,025 bytes":   func() error { return os.WriteFile(path, []byte("[iperf]\n#"+strings.Repeat("x", 1016)+"\n"), 0o600) },
		"a cap key": func() error {
			return os.WriteFile(path, []byte("[iperf]\nduration = 9\n[data_cap]\nwired_mb = 1\n"), 0o600)
		},
	}
	for name, do := range plant {
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		if err := do(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		// the file read itself refuses what is not the daemon's own small regular file (the
		// reader's own size and key checks are the second lock)
		if _, err := b.file.Read(); (err == nil) != (name == "a cap key") {
			t.Errorf("%s: the file read gave %v", name, err)
		}
		s := b.read()
		if got := s.Override; got.State != speedconf.OverrideRefused || got.Code == "" || got.Web != 0 {
			t.Errorf("%s: override %+v", name, got)
		}
		if s.Iperf.Duration != 5 {
			t.Errorf("%s: duration %d", name, s.Iperf.Duration)
		}
	}
}
