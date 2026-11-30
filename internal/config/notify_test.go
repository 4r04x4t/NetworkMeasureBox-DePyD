package config

import (
	"errors"
	"os"
	"regexp"
	"slices"
	"strconv"
	"testing"

	"nmb/internal/identity"
)

// TestApplyRestart: a saved key with apply restart:<c> restarts c once per save, and the result
// says done (REQ-TS-0206); a live key restarts nothing.
func TestApplyRestart(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	var restarted []string
	opts := b.options()
	opts.Restart = func(c string) error { restarted = append(restarted, c); return nil }
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	res, err := update(s, "api", set("web.port", "8081"), set("web.host", "0.0.0.0"), set("iperf.duration", "20"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(restarted, []string{"web"}) || len(res.Apply) != 1 || res.Apply[0] != (ApplyOutcome{"web", ApplyDone}) {
		t.Fatalf("restarted %v, apply %+v", restarted, res.Apply)
	}
	restarted = nil
	if res, _ := update(s, "api", set("iperf.duration", "21")); len(restarted) != 0 || len(res.Apply) != 0 {
		t.Fatal("a live key restarted something")
	}
}

// TestApplyFailureReported: a restart that fails is reported failed in Result.Apply and the
// status, never as done; the save itself stands.
func TestApplyFailureReported(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	opts := b.options()
	opts.Restart = func(string) error { return errors.New("unit failed") }
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	res, err := update(s, "api", set("web.port", "8081"))
	if err != nil || len(res.Apply) != 1 || res.Apply[0].State != ApplyFailed || get(t, s, "web.port") != "8081" {
		t.Fatalf("%+v %v", res, err)
	}
	if st := s.Status(); !slices.Equal(st.ApplyFailed, []string{"web"}) {
		t.Fatalf("status %+v", st)
	}
}

// TestSubscriberNoticesMerge: a subscriber that does not take its notice gets one merged
// notice: the newest id, the union of the keys, at most 16 origins and a count of the others;
// merges are counted (brief 5.5).
func TestSubscriberNoticesMerge(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	s := b.open()
	sub := s.Subscribe()
	var last Result
	for i := range 3 {
		r, err := update(s, "api", set("iperf.duration", strconv.Itoa(20+i)))
		if err != nil {
			t.Fatal(err)
		}
		last = r
	}
	r, err := update(s, "cli", set("web.port", "8090"))
	if err != nil {
		t.Fatal(err)
	}
	last = r
	waitSignal(t, sub.Ready(), "notice")
	n, ok := sub.Take()
	if !ok || n.ID != last.Snapshot || !slices.Equal(n.Keys, []string{"iperf.duration", "web.port"}) ||
		!slices.Equal(n.Origins, []string{"api", "cli"}) || sub.Lagging() != 3 {
		t.Fatalf("notice %+v lagging %d", n, sub.Lagging())
	}
	if _, ok := sub.Take(); ok {
		t.Fatal("a taken notice stayed")
	}
	for i := range maxOrigins + 2 {
		sub.add(n.ID, []string{"k"}, "o"+strconv.Itoa(i))
	}
	if n, _ := sub.Take(); len(n.Origins) != maxOrigins || n.More != 2 {
		t.Fatalf("origins %d more %d", len(n.Origins), n.More)
	}
}

// TestPasswordChangeNotified: a change of the admin password hash reaches subscribers by name
// (the notice P-03 relies on for REQ-RE-0291's credentials note); an outside change is noticed
// too.
func TestPasswordChangeNotified(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	s := b.open()
	sub := s.Subscribe()
	if _, err := update(s, "api", set(keyAdminHash, "$pbkdf2-sha256$i=600000$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")); err != nil {
		t.Fatal(err)
	}
	if n, ok := sub.Take(); !ok || !slices.Contains(n.Keys, keyAdminHash) {
		t.Fatalf("notice %+v", n)
	}
	replaceFile(t, b, "[web]\nport = 8080\nadmin_password_hash =\n", 0o600)
	s.Reload()
	if n, ok := sub.Take(); !ok || !slices.Contains(n.Keys, keyAdminHash) || n.Origins[0] != "outside" {
		t.Fatalf("outside notice %+v", n)
	}
}

// TestBaseOfOtherRunIsConflict: a change set made from a snapshot of another run of the store
// is refused with conflict and writes nothing; one of this run is saved (F-04a 3.10.2, O-F04-013).
func TestBaseOfOtherRunIsConflict(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	s := b.open()
	old := s.Snapshot().ID()
	_ = s.Close()
	s2 := b.open()
	if _, err := s2.Writer("api").UpdateFrom(t.Context(), old, []Change{set("web.port", "8081")}); codeOf(err) != codeConflict {
		t.Fatalf("base of another run: %v", err)
	}
	if b.read() != "[web]\nport = 8080\n" {
		t.Fatal("a conflict wrote")
	}
	if _, err := s2.Writer("api").UpdateFrom(t.Context(), s2.Snapshot().ID(), []Change{set("web.port", "8081")}); err != nil {
		t.Fatal(err)
	}
}

// TestEventsSeverities: every event kind the store emits has a severity of F-04c 3.3's list
// (info, warn, error, crit) in its table, the box id kinds included, and every emitted event
// carries it; one config_saved per save plus one config_security_change per access key (T-11,
// O-F04-127, O-F04-129).
func TestEventsSeverities(t *testing.T) {
	seen := emittedKinds(t)
	for _, k := range []string{kindSecurity, kindConflict, identity.EventCreated, identity.EventUnreadable, identity.EventReplaced} {
		seen[k] = true
	}
	if len(seen) < 15 {
		t.Fatalf("only %d kinds found", len(seen))
	}
	for k := range seen {
		if sev := eventSeverity[k]; !slices.Contains([]string{"info", "warn", "error", "crit"}, sev) {
			t.Errorf("kind %s has severity %q", k, sev)
		}
	}
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	s := b.open()
	if _, err := update(s, "api", set("web.port", "8081"), set("web.auth_enabled", "false")); err != nil {
		t.Fatal(err)
	}
	saved, security := countEvents(t, b.events)
	access := 0
	for _, n := range []string{"web.port", "web.auth_enabled"} {
		if k, _ := b.tab.Lookup(n); k.AccessKey {
			access++
		}
	}
	if saved != 1 || security != access || access == 0 {
		t.Fatalf("saved %d security %d", saved, security)
	}
}

// emittedKinds are the kinds the package's sources emit.
func emittedKinds(t *testing.T) map[string]bool {
	t.Helper()
	re := regexp.MustCompile(`s\.emit\("([a-z_]+)"`)
	src := regexp.MustCompile(`^[a-z]+\.go$`)
	seen := map[string]bool{}
	files, _ := os.ReadDir(".")
	for _, f := range files {
		if !src.MatchString(f.Name()) {
			continue
		}
		data, err := os.ReadFile(f.Name()) // #nosec G304 -- a source file of this package
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllSubmatch(data, -1) {
			seen[string(m[1])] = true
		}
	}
	return seen
}

// countEvents checks each event's severity and counts the save and security events.
func countEvents(t *testing.T, events []Event) (saved, security int) {
	t.Helper()
	for _, e := range events {
		if e.Severity != eventSeverity[e.Kind] || e.Severity == "" {
			t.Errorf("event %+v", e)
		}
		switch e.Kind {
		case "config_saved":
			saved++
		case kindSecurity:
			security++
		}
	}
	return saved, security
}
