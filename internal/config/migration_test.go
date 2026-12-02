package config

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"nmb/internal/config/ini"
	"nmb/internal/config/migrate"
	"nmb/internal/ipc"
	"nmb/internal/pwhash"
)

// TestLinePlanReadBack: a migration line that would not read back as written (here a value
// with surrounding spaces, which the reader trims) refuses the save (brief 3.10.4).
func TestLinePlanReadBack(t *testing.T) {
	p := linePlan([]ini.Edit{{Section: "speedtest", Key: "user_agent", Value: " padded "}})
	if _, _, _, err := p(reading{text: []byte("[speedtest]\n"), state: StateOK}); err == nil {
		t.Fatal("a line that does not read back was accepted")
	}
	p = linePlan([]ini.Edit{{Section: "speedtest", Key: "user_agent", Value: "fine"}})
	if _, _, _, err := p(reading{text: []byte("[speedtest]\n"), state: StateOK}); err != nil {
		t.Fatal(err)
	}
}

func netID(c byte) string { return strings.Repeat(string(c), 64) }

func trustAnswer(ids ...string) []byte {
	nets := make([]migrate.MigratedNetwork, 0, len(ids))
	for _, id := range ids {
		nets = append(nets, migrate.MigratedNetwork{ID: id, MarkedTS: 7})
	}
	b, _ := json.Marshal(migrate.TrustAnswer{StateID: "a6-bot", Networks: nets})
	return b
}

// openMigrating opens a store at the start-up step with a fake netd.
func (b *pendBed) openMigrating(answer []byte, owner bool) *Store {
	b.t.Helper()
	opts := b.options()
	opts.Startup = true
	opts.Trust = TrustSource{
		Call:       func(context.Context) ([]byte, bool, error) { return answer, owner, nil },
		KnownState: func(id string) bool { return id == "a6-bot" },
	}
	opts.Events = func(e Event) {
		select {
		case b.kinds <- e.Kind:
		default:
		}
	}
	s, err := Open(opts)
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(func() { _ = s.Close() })
	return s
}

// TestTrustFoldAtStart: the migration save folds netd's migrated trust (ids not yet present,
// label "", the file's marked_ts); a peer that is not netd's user and a bad id fold nothing; a
// second start adds nothing (idempotent); more than 32 entries fold nothing and give
// trust_fold_full (3.5.27, O-F04-159).
func TestTrustFoldAtStart(t *testing.T) {
	b := newPendBed(t)
	b.write("[uplink_trust]\nnetworks = [{\"id\":\"" + netID('a') + "\",\"label\":\"home\",\"marked_ts\":1}]\n")
	for _, bad := range []struct {
		ans   []byte
		owner bool
	}{{trustAnswer(netID('b')), false}, {trustAnswer("NOT-AN-ID"), true}} {
		s := b.openMigrating(bad.ans, bad.owner)
		b.waitKind("config_trust_fold_refused")
		if strings.Contains(b.read(), netID('b')) {
			t.Fatal("a refused answer was folded")
		}
		_ = s.Close()
	}
	s := b.openMigrating(trustAnswer(netID('a'), netID('b')), true)
	want := `[{"id":"` + netID('a') + `","label":"home","marked_ts":1},{"id":"` + netID('b') + `","label":"","marked_ts":7}]`
	if !strings.Contains(b.read(), want) {
		t.Fatalf("fold wrote %q", b.read())
	}
	vs, _ := s.Versions()
	_ = s.Close()
	s2 := b.openMigrating(trustAnswer(netID('b')), true)
	if vs2, _ := s2.Versions(); len(vs2) != len(vs) {
		t.Fatal("a second fold wrote again")
	}
	_ = s2.Close()
	var full []string
	for i := range 32 {
		full = append(full, `{"id":"`+strings.Repeat("0", 62)+string("0123456789abcdef"[i/16])+string("0123456789abcdef"[i%16])+`","label":"","marked_ts":1}`)
	}
	b.write("[uplink_trust]\nnetworks = [" + strings.Join(full, ",") + "]\n")
	before := b.read()
	_ = b.openMigrating(trustAnswer(netID('c')), true)
	b.waitKind("config_trust_fold_full")
	if b.read() != before {
		t.Fatal("a full fold wrote")
	}
}

// TestMigrationSave: one save with reason migration writes the admin hash of a plain password
// (3.11.4) and converts schedule shorthand (3.6); the plain line stays; nothing else changes.
func TestMigrationSave(t *testing.T) {
	b := newPendBed(t)
	b.write("[web]\nport = 8080\nadmin_password = Plain-Admin-Example\n\n[speedtest]\nschedule_cron = every 30 minutes\n")
	s := b.openMigrating(nil, true)
	text := b.read()
	if !strings.Contains(text, "admin_password = Plain-Admin-Example") || !strings.Contains(text, "schedule_cron = */30 * * * *") {
		t.Fatalf("file %q", text)
	}
	if ok, _ := pwhash.Verify("Plain-Admin-Example", s.Snapshot().Secret(keyAdminHash).Reveal()); !ok {
		t.Fatal("the written hash does not verify")
	}
	vs, _ := s.Versions()
	if len(vs) != 1 || !strings.HasSuffix(vs[0], ".migration") {
		t.Fatalf("versions %v", vs)
	}
}

// TestBridgeHandover: config.bridge_handover (root only) writes the bridge form of the agent
// lines: a custom value → custom plus the value; none → nmb_identity plus the own identity text
// for Python (brief 3.9, O-F04-188).
func TestBridgeHandover(t *testing.T) {
	b := newBed(t)
	b.write("[speedtest]\nuser_agent = My-Agent-Example\n")
	opts := b.options()
	opts.Version = "1.2.3"
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	v := s.HandoverVerb()
	if len(v.Callers.Components) != 1 || v.Callers.Components[0] != "priv" || v.Callers.AnyComponent {
		t.Fatalf("callers %+v", v.Callers)
	}
	if _, err := v.Handle(t.Context(), &ipc.Request{}); err != nil {
		t.Fatal(err)
	}
	if text := b.read(); !strings.Contains(text, "user_agent_mode = custom") || !strings.Contains(text, "user_agent = My-Agent-Example") {
		t.Fatalf("custom form %q", text)
	}
	b.write("[speedtest]\nuser_agent_mode = nmb_identity\nuser_agent = old\n")
	if _, err := s.BridgeHandover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if text := b.read(); !strings.Contains(text, "user_agent_mode = nmb_identity") ||
		!strings.Contains(text, "user_agent = NetworkMeasureBox/1.2.3 (python)") {
		t.Fatalf("identity form %q", text)
	}
}

// TestAgentForwardWaitsForReader: while a Python reader of the agent lines remains, the start
// keeps their bridge form (brief 3.9).
func TestAgentForwardWaitsForReader(t *testing.T) {
	b := newBed(t)
	const text = "[speedtest]\nuser_agent_mode = nmb_identity\nuser_agent = NetworkMeasureBox/1.0 (python)\n"
	b.write(text)
	opts := b.options()
	opts.Startup = true
	opts.Bridge = bridgeIn{PythonReader: true, StateID: "s-test", Writer: "native"}.factsFor()
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if b.read() != text {
		t.Fatalf("the bridge form was rewritten while a reader remains: %q", b.read())
	}
}
