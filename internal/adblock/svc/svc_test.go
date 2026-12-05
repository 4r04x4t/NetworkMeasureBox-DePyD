//go:build !router

package svc

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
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
	raw, _ := os.ReadFile(p)                                                                     // #nosec G304 -- the test's folder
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
	for raw, want := range map[string]int{
		`{"link":"eth1","addr":"198.51.100.1/24","segments":[{"link":"wlan0","addr":"198.51.101.1/24"}]}`: 1,
		`{"link":"eth1","addr":"198.51.100.1/24","segments":[{"link":"eth1","addr":"198.51.101.1/24"}]}`:  0,
		`{"link":"eth1","addr":"198.51.100.1/24","segments":[{"link":"wlan0","addr":"0.0.0.0/0"}]}`:       0,
		`{"link":"eth1","addr":"198.51.100.1/24","segments":[{"link":"a","addr":"198.51.101.1/24"},{"link":"b","addr":"198.51.102.1/24"},{"link":"c","addr":"198.51.103.1/24"},{"link":"d","addr":"198.51.104.1/24"},{"link":"e","addr":"198.51.105.1/24"}]}`: 0,
	} {
		if err := os.WriteFile(p, []byte(raw), 0o600); err != nil { // #nosec G703 -- the test's own folder
			t.Fatal(err)
		}
		l, ok := ReadLAN(p)
		if !ok || len(l.ExtraSegments()) != want {
			t.Errorf("%s: %v %d", raw, ok, len(l.ExtraSegments()))
		}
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

// The owner's rules: allow beats deny beats the lists, a name covers the names below it, the
// rules survive a restart, bad names and a full list are refused, a broken state file keeps
// only valid names.
func TestRules(t *testing.T) {
	dir := t.TempDir()
	s, _ := newSvc(t, dir)
	yes, no := true, false
	for _, r := range []Request{{Verb: "rules.set", Kind: "deny", Name: "Ads.Example.", Enabled: &yes},
		{Verb: "rules.set", Kind: "allow", Name: "ok.ads.example", Enabled: &yes}} {
		if rep := s.Call(r); !rep.OK {
			t.Fatalf("%+v: %+v", r, rep)
		}
	}
	rules := s.h.Policy.Load().Rules
	for name, want := range map[string]bool{"ads.example": true, "x.ads.example": true, "ok.ads.example": false, "a.ok.ads.example": false, "example": false} {
		if got, _ := rules.Decide(name); got != want {
			t.Errorf("%s: %v", name, got)
		}
	}
	again, _ := newSvc(t, dir)
	if st := again.Status(); fmt.Sprint(st.Allow, st.Deny) != "[ok.ads.example] [ads.example]" {
		t.Fatalf("not kept: %+v %+v", st.Allow, st.Deny)
	}
	for _, r := range []Request{{Verb: "rules.set", Kind: "deny", Name: "192.0.2.1", Enabled: &yes}, {Verb: "rules.set", Kind: "deny", Name: "localhost", Enabled: &yes},
		{Verb: "rules.set", Kind: "regex", Name: "a.example", Enabled: &yes}, {Verb: "rules.set", Kind: "deny", Name: "a b.example", Enabled: &yes},
		{Verb: "rules.set", Kind: "deny", Name: "a.example"}} {
		if rep := s.Call(r); rep.Code != "invalid" {
			t.Errorf("%+v: %+v", r, rep)
		}
	}
	if rep := s.Call(Request{Verb: "rules.set", Kind: "deny", Name: "ads.example", Enabled: &no}); fmt.Sprint(rep.OK, s.Status().Deny) != "true []" {
		t.Fatal("remove")
	}
}

// The rule list is bounded, and a state file's rules are cleaned when read.
func TestRulesBounds(t *testing.T) {
	dir := t.TempDir()
	s, _ := newSvc(t, dir)
	yes := true
	s.mu.Lock()
	for i := range MaxRules {
		s.st.Deny = append(s.st.Deny, fmt.Sprintf("n%d.example", i))
	}
	s.mu.Unlock()
	if rep := s.Call(Request{Verb: "rules.set", Kind: "deny", Name: "more.example", Enabled: &yes}); rep.Code != "full" {
		t.Fatalf("over the bound: %+v", rep)
	}
	_ = os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"format":"nmb-adblock-state/1","blocking":true,"deny":["../x","ok.example","ok.example","192.0.2.4"]}`), 0o600)
	if st := (Store{Dir: dir}).Load(); fmt.Sprint(st.Deny) != "[ok.example]" {
		t.Fatalf("loaded %v", st.Deny)
	}
}

// The owner's upstream choice from nmb-netd's LAN file: custom upstreams win over the line's
// resolvers; the fallback list is used only when none of them is usable; a bad list is ignored.
func TestUpstreamChoice(t *testing.T) {
	dir := t.TempDir()
	s, _ := newSvc(t, dir)
	s.Resolver = func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("192.0.2.53")} }
	s.Own = func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("198.51.100.1")} }
	addrsOf := func() []string {
		var out []string
		for _, st := range s.pool.States() {
			if st.Skipped == "" {
				out = append(out, st.Addr)
			}
		}
		return out
	}
	write := func(text string) {
		if err := os.WriteFile(s.LANPath, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ file, want string }{
		{``, "192.0.2.53:53"},
		{`{"link":"lan0","addr":"192.168.100.1/24"}`, "192.0.2.53:53"},
		{`{"link":"lan0","addr":"192.168.100.1/24","upstreams":["203.0.113.1","203.0.113.2"]}`, "203.0.113.1:53 203.0.113.2:53"},
		{`{"link":"lan0","addr":"192.168.100.1/24","upstreams":["198.51.100.1"],"fallback":["203.0.113.9"]}`, "203.0.113.9:53"},
		{`{"link":"lan0","addr":"192.168.100.1/24","upstreams":["not an address"]}`, "192.0.2.53:53"},
	} {
		write(c.file)
		s.refreshUpstreams()
		if got := strings.Join(addrsOf(), " "); got != c.want {
			t.Errorf("%s: %s, want %s", c.file, got, c.want)
		}
	}
}
