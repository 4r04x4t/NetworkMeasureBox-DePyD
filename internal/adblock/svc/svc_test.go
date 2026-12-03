//go:build !router

package svc

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func newSvc(t *testing.T, dir string) (*Service, *clock.FakeClock) {
	t.Helper()
	clk := clock.New(time.Unix(1700000000, 0), time.UTC)
	s := New(clk, Store{Dir: dir})
	s.LANPath = filepath.Join(dir, "lan.json")
	s.mu.Lock()
	s.st = s.Store.Load()
	s.restoreDay()
	s.mu.Unlock()
	s.rebuild()
	return s, clk
}

// T-N12-27 (this slice's verbs): real outcomes; on/off/pause; a list enabled shows with its
// terms; the share is null without queries; the state survives a new process.
func TestVerbs(t *testing.T) {
	dir := t.TempDir()
	s, clk := newSvc(t, dir)
	checkFresh(t, s.Status())
	yes := true
	if r := s.Call(Request{Verb: "set_state", State: "off"}); !r.OK || s.Status().State != "off" {
		t.Fatal("not off")
	}
	if r := s.Call(Request{Verb: "pause", Seconds: 60}); !r.OK || s.Status().State != "paused" {
		t.Fatal("pause")
	}
	clk.Advance(61 * time.Second)
	if s.Status().State != "on" {
		t.Fatal("the pause did not end")
	}
	if r := s.Call(Request{Verb: "lists.set", Preset: "adaway", Enabled: &yes}); !r.OK {
		t.Fatal("enable")
	}
	again, _ := newSvc(t, dir)
	if v := again.Status().Lists[0]; !v.Enabled || v.Licence != "CC-BY-3.0" || v.Terms != "attribution" {
		t.Fatalf("not kept: %+v", v)
	}
}

// checkFresh: a new box blocks, counts nothing yet, listens nowhere, has no upstream and no list.
func checkFresh(t *testing.T, st Status) {
	t.Helper()
	if st.State != "on" || st.Today.Share != nil || st.Listening != nil || st.Code != "no_upstream" || len(st.Lists) != 4 || st.Lists[0].Enabled {
		t.Fatalf("%+v", st)
	}
}

// Refusals are real outcomes, and nothing changes.
func TestVerbRefusals(t *testing.T) {
	s, _ := newSvc(t, t.TempDir())
	yes := true
	for _, r := range []Request{{Verb: "set_state", State: "maybe"}, {Verb: "pause", Seconds: 0}, {Verb: "pause", Seconds: 86401},
		{Verb: "lists.set", Preset: "nope", Enabled: &yes}, {Verb: "lists.set", Preset: "adaway"}, {Verb: "drop_tables"}} {
		if rep := s.Call(r); rep.OK || rep.Code != "invalid" {
			t.Errorf("%+v: %+v", r, rep)
		}
	}
	if st := s.Status(); st.State != "on" || st.Lists[0].Enabled {
		t.Fatalf("a refusal changed the state: %+v", st)
	}
}

// The list names survive a restart; a changed file is no names (its hash is checked).
func TestNames(t *testing.T) {
	dir := t.TempDir()
	st := Store{Dir: dir}
	if err := st.SaveNames("adaway", []string{"ads.example.com", "tracker.example.net"}); err != nil {
		t.Fatal(err)
	}
	if n := st.LoadNames("adaway"); len(n) != 2 {
		t.Fatalf("%v", n)
	}
	p := filepath.Join(dir, "list-adaway.names")
	raw, _ := os.ReadFile(p) // #nosec G304 -- the test's folder
	if err := os.WriteFile(p, append(raw, []byte("\nevil.example.com")...), 0o600); err != nil { // #nosec G703 -- the test's own folder
		t.Fatal(err)
	}
	if n := st.LoadNames("adaway"); n != nil {
		t.Fatalf("a changed file was read: %v", n)
	}
	if err := st.Save(State{Blocking: false}); err != nil || st.Load().Blocking {
		t.Fatal("state not saved")
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"format":"x","blocking":false}`), 0o600); err != nil || !st.Load().Blocking {
		t.Fatal("a foreign state file was read")
	}
}

func TestReadLAN(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "lan.json")
	for raw, ok := range map[string]bool{
		`{"link":"eth1","addr":"198.51.100.1/24"}`: true, `{"link":"","addr":"198.51.100.1/24"}`: false,
		`{"link":"eth1","addr":"0.0.0.0/0"}`: false, `{"link":"eth1","addr":"127.0.0.1/8"}`: false, `{"link":"eth1"}`: false,
		`{"link":"a-very-long-link-name","addr":"198.51.100.1/24"}`: false, `not json`: false,
	} {
		if err := os.WriteFile(p, []byte(raw), 0o600); err != nil { // #nosec G703 -- the test's own folder
			t.Fatal(err)
		}
		if _, got := ReadLAN(p); got != ok {
			t.Errorf("%s: %v", raw, got)
		}
	}
	if _, ok := ReadLAN(filepath.Join(dir, "none")); ok {
		t.Error("no file read as a LAN")
	}
}

// The day: counts survive a restart on the same day, start again at midnight.
func TestDay(t *testing.T) {
	dir := t.TempDir()
	s, clk := newSvc(t, dir)
	s.h.Stats.Queries.Add(10)
	s.h.Stats.Blocked.Add(4)
	s.saveDay()
	again, _ := newSvc(t, dir)
	st := again.Status()
	if st.Today.Queries != 10 || st.Today.Share == nil || *st.Today.Share != 0.4 || st.Today.Since != 1700000000 {
		t.Fatalf("%+v", st.Today)
	}
	clk.Advance(24 * time.Hour)
	s.rollDay()
	if s.Status().Today.Queries != 0 {
		t.Fatal("a new day kept the counts")
	}
}
