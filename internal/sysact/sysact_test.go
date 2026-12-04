//go:build !router

package sysact

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

const id1, id2 = "0123456789abcdef", "fedcba9876543210"

func TestParseWantClosedForm(t *testing.T) {
	good := []string{
		`{"action":"reboot","id":"` + id1 + `","at":5}`,
		`{"action":"restart","unit":"all","id":"` + id1 + `","at":5}`,
		`{"action":"restart","unit":"nmbd.service","id":"` + id1 + `","at":5}`,
		`{"action":"tasks","id":"` + id1 + `","at":5}`,
		`{"action":"journal","unit":"system","lines":50,"id":"` + id1 + `","at":5}`,
		`{"action":"updates","id":"` + id1 + `","at":5}`,
	}
	for _, s := range good {
		if _, err := ParseWant([]byte(s)); err != nil {
			t.Errorf("refused %s", s)
		}
	}
	bad := []string{
		`{"action":"restart","unit":"sshd.service","id":"` + id1 + `","at":5}`,        // not on the allow list
		`{"action":"restart","unit":"../nmbd.service","id":"` + id1 + `","at":5}`,     // path
		`{"action":"journal","unit":"sshd.service","id":"` + id1 + `","at":5}`,        // not on the allow list
		`{"action":"journal","unit":"system","lines":5000,"id":"` + id1 + `","at":5}`, // bound
		`{"action":"reboot","unit":"nmbd.service","id":"` + id1 + `","at":5}`,         // member the action does not take
		`{"action":"kill","id":"` + id1 + `","at":5}`,                                 // unknown action
		`{"action":"tasks","id":"` + id1 + `"}`,                                       // no time
		`{"action":"tasks","id":"XYZ","at":5}`,                                        // bad id
		`{"action":"tasks","id":"` + id1 + `","at":5,"pid":1}`,                        // unknown member
		`{"action":"tasks","id":"` + id1 + `","at":5}{}`,                              // two objects
		`{"action":"tasks","id":"` + id1 + `","at":5,"x":"` + strings.Repeat("a", 300) + `"}`,
	}
	for _, s := range bad {
		if _, err := ParseWant([]byte(s)); err == nil {
			t.Errorf("accepted %s", s)
		}
	}
	if w, _ := ParseWant([]byte(`{"action":"journal","unit":"nmbd.service","id":"` + id1 + `","at":5}`)); w.Lines != LinesDefault {
		t.Errorf("default lines %d", w.Lines)
	}
}

type fakeSys struct {
	loaded   map[string]bool
	calls    []string
	failBoot bool
	saved    *[]Result
}

func (f *fakeSys) Loaded(u string) bool { return f.loaded[u] }
func (f *fakeSys) Restart(u string) error {
	f.calls = append(f.calls, "restart "+u)
	return nil
}
func (f *fakeSys) Reboot() error {
	f.calls = append(f.calls, "reboot after "+strings.Repeat("s", len(*f.saved)))
	if f.failBoot {
		return errors.New("no")
	}
	return nil
}
func (f *fakeSys) Tasks() ([]Task, error) { return []Task{{PID: 1, Name: "init"}}, nil }
func (f *fakeSys) Journal(u string, n int) ([]Line, error) {
	f.calls = append(f.calls, "journal "+u)
	return []Line{{TimeUS: 1, Message: "m"}}, nil
}
func (f *fakeSys) Updates() (Updates, error) { return Updates{Manager: "none"}, nil }
func (f *fakeSys) OoklaInstall() error {
	f.calls = append(f.calls, "ookla install")
	return nil
}
func (f *fakeSys) OoklaWithdraw() error {
	f.calls = append(f.calls, "ookla withdraw")
	return nil
}

type memStore struct {
	last  string
	saved []Result
}

func (m *memStore) LastID() string            { return m.last }
func (m *memStore) SetLastID(id string) error { m.last = id; return nil }
func (m *memStore) Save(r Result) error       { m.saved = append(m.saved, r); return nil }

func applier(now int64, loaded ...string) (*Applier, *fakeSys, *memStore) {
	st := &memStore{}
	l := map[string]bool{}
	for _, u := range loaded {
		l[u] = true
	}
	fs := &fakeSys{loaded: l, saved: &st.saved}
	return &Applier{Sys: fs, Store: st, Now: func() int64 { return now }}, fs, st
}

func want(action, unit, id string, at int64) []byte {
	s := `{"action":"` + action + `","id":"` + id + `","at":` + itoa(at)
	if unit != "" {
		s += `,"unit":"` + unit + `"`
	}
	return []byte(s + "}")
}

func itoa(n int64) string {
	b := []byte{}
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func TestSameRequestOnlyOnce(t *testing.T) {
	a, fs, _ := applier(1000, "nmbd.service")
	a.Run(want("restart", "nmbd.service", id1, 1000))
	if _, done := a.Run(want("restart", "nmbd.service", id1, 1000)); done {
		t.Fatal("a re-trigger repeated the request")
	}
	if len(fs.calls) != 1 {
		t.Fatalf("calls %v", fs.calls)
	}
}

func TestStaleRequestDoesNothing(t *testing.T) {
	a, fs, st := applier(1000 + MaxAgeS + 1)
	r, _ := a.Run(want("reboot", "", id1, 1000))
	if r.Outcome != OutStale || len(fs.calls) != 0 || len(st.saved) != 1 {
		t.Fatalf("stale reboot: %+v %v", r, fs.calls)
	}
}

func TestRebootSavedBeforeReboot(t *testing.T) {
	a, fs, st := applier(1000)
	r, _ := a.Run(want("reboot", "", id1, 1000))
	if r.Outcome != OutRebooting || len(st.saved) != 1 || fs.calls[0] != "reboot after s" {
		t.Fatalf("%+v %v %d", r, fs.calls, len(st.saved))
	}
	a2, fs2, st2 := applier(1000)
	fs2.failBoot = true
	r, _ = a2.Run(want("reboot", "", id2, 1000))
	if r.Outcome != OutFailed || st2.saved[len(st2.saved)-1].Outcome != OutFailed {
		t.Fatalf("failed reboot not published: %+v", r)
	}
}

func TestRestartAllOnlyInstalledAllowListed(t *testing.T) {
	a, fs, _ := applier(1000, "nmbd.service", "nmb-bot.service", "sshd.service")
	r, _ := a.Run(want("restart", "all", id1, 1000))
	if !slices.Equal(fs.calls, []string{"restart nmbd.service", "restart nmb-bot.service"}) || r.Outcome != OutOK {
		t.Fatalf("%v %+v", fs.calls, r)
	}
	a, fs, _ = applier(1000)
	r, _ = a.Run(want("restart", "nmb-wg.service", id2, 1000))
	if r.Outcome != OutRefused || len(fs.calls) != 0 {
		t.Fatalf("not installed: %+v %v", r, fs.calls)
	}
}

func TestReadOnlyActions(t *testing.T) {
	a, _, st := applier(1000)
	a.Run(want("tasks", "", id1, 1000))
	a.Run([]byte(`{"action":"journal","unit":"nmbd.service","lines":20,"id":"` + id2 + `","at":1000}`))
	if len(st.saved) != 2 || len(st.saved[0].Tasks) != 1 || len(st.saved[1].Journal) != 1 {
		t.Fatalf("%+v", st.saved)
	}
}

func TestTasksFromProc(t *testing.T) {
	proc := fstest.MapFS{
		"1/stat":    {Data: []byte("1 (systemd) S 0 1 1 0 -1 4194560 1 1 1 1 250 150 0 0 20 0 1 0 1 1 1")},
		"1/status":  {Data: []byte("Name:\tsystemd\nUid:\t0\t0\t0\t0\nVmRSS:\t  12000 kB\n")},
		"2/stat":    {Data: []byte("2 (kthreadd) S 0 0 0 0 -1 1 0 0 0 0 0 0 0 0 20 0 1 0 1 0 0")},
		"2/status":  {Data: []byte("Name:\tkthreadd\nUid:\t0\t0\t0\t0\n")},
		"77/stat":   {Data: []byte("77 (a (b) c) R 1 1 1 0 -1 1 0 0 0 0 100 0 0 0 20 0 1 0 1 1 1")},
		"77/status": {Data: []byte("Uid:\t1000\t1000\t1000\t1000\nVmRSS:\t500 kB\n")},
		"self/stat": {Data: []byte("x")},
		"net/dev":   {Data: []byte("x")},
		"88/stat":   {Data: []byte("garbage")},
		"88/status": {Data: []byte("Uid:\t0\nVmRSS:\t1 kB\n")},
	}
	got := TasksFrom(proc, map[int]string{0: "root"})
	if len(got) != 2 || got[0].PID != 1 || got[0].CPUS != 4 || got[0].User != "root" || got[1].Name != "a (b) c" || got[1].User != "" {
		t.Fatalf("%+v", got)
	}
}

func TestParseJournal(t *testing.T) {
	in := `{"__REALTIME_TIMESTAMP":"1700000000000000","PRIORITY":"3","_SYSTEMD_UNIT":"nmbd.service","MESSAGE":"bad\u001b[31m thing"}
not json
{"__REALTIME_TIMESTAMP":"1700000000000001","MESSAGE":[104,105]}
{"MESSAGE":"no time"}`
	got := ParseJournal([]byte(in), 10)
	if len(got) != 2 || got[0].Priority != 3 || strings.ContainsRune(got[0].Message, 0x1b) || got[1].Message != "hi" || got[1].Priority != 6 {
		t.Fatalf("%+v", got)
	}
	long := `{"__REALTIME_TIMESTAMP":"1","MESSAGE":"` + strings.Repeat("x", 2000) + `"}`
	if g := ParseJournal([]byte(long), 1); len(g[0].Message) != MsgMax {
		t.Fatalf("not bounded: %d", len(g[0].Message))
	}
}

func TestParseManagers(t *testing.T) {
	apt := "Reading package lists...\nInst libc6 [2.39-0] (2.39-1 Ubuntu:26.04/resolute-updates [arm64])\nConf libc6 (2.39-1)\nInst curl [8] (9 x)\n"
	if u := ParseApt([]byte(apt)); *u.Count != 2 || u.Packages[1] != "curl" {
		t.Fatalf("apt %+v", u)
	}
	dnfOut := "\nkernel.x86_64   6.18.1-200.fc43   updates\nvim.x86_64 2:9.1-1.fc43 updates\nObsoleting Packages\nold.x86_64 1 updates\n"
	if u := ParseDnf([]byte(dnfOut)); *u.Count != 2 {
		t.Fatalf("dnf %+v", u)
	}
	os := `{"deployments":[{"booted":false,"staged":true,"version":"43.2"},{"booted":true,"version":"43.1"}],"cached-update":{"version":"43.2"}}`
	u, ok := ParseOstree([]byte(os))
	if !ok || !*u.Staged || u.Version != "43.1" || u.Cached != "43.2" {
		t.Fatalf("ostree %+v", u)
	}
	if _, ok := ParseOstree([]byte(`{}`)); ok {
		t.Fatal("empty status accepted")
	}
}

func FuzzParseWant(f *testing.F) {
	f.Add([]byte(`{"action":"restart","unit":"all","id":"` + id1 + `","at":5}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		w, err := ParseWant(b)
		if err == nil && (!IDOK(w.ID) || !w.argsOK()) {
			t.Fatalf("accepted %q", b)
		}
	})
}

func FuzzParsers(f *testing.F) {
	f.Add([]byte("1 (x) S 0 1 1 0 -1 1 1 1 1 1 2 3 0"))
	f.Fuzz(func(t *testing.T, b []byte) {
		_, _ = ParseStat(b)
		_, _, _ = ParseStatus(b)
		for _, l := range ParseJournal(b, 5) {
			if len(l.Message) > MsgMax {
				t.Fatal("unbounded")
			}
		}
		_ = ParseApt(b)
		_ = ParseDnf(b)
		_, _ = ParseOstree(b)
		_ = ParsePasswd(b)
	})
}
