package config

import (
	"slices"
	"strings"
	"testing"
)

// TestAccessKeyEvents: a save gives one config_saved (info) plus one config_security_change
// (warn) per access key it changed, names only (F04a-R20, O-F04-127); a refused change set gives
// config_invalid (warn).
func TestAccessKeyEvents(t *testing.T) {
	b := newBed(t)
	s := b.open()
	if _, err := update(s, "api", set("web.auth_enabled", "false"), set("collector.share_diagnostics", "true"),
		set("iperf.duration", "15")); err != nil {
		t.Fatal(err)
	}
	want := []Event{
		{Kind: "config_saved", Channel: "api", Keys: []string{"web.auth_enabled", "collector.share_diagnostics", "iperf.duration"}, Severity: "info"},
		{Kind: "config_security_change", Channel: "api", Keys: []string{"web.auth_enabled"}, Severity: "warn"},
		{Kind: "config_security_change", Channel: "api", Keys: []string{"collector.share_diagnostics"}, Severity: "warn"},
	}
	if !slices.EqualFunc(b.events, want, eventEqual) {
		t.Fatalf("events %+v\nwant %+v", b.events, want)
	}
	b.events = nil
	if _, err := update(s, "api", set("iperf.duration", "16")); err != nil {
		t.Fatal(err)
	}
	if len(b.events) != 1 || b.events[0].Kind != "config_saved" {
		t.Fatalf("a plain key gave %+v", b.events)
	}
	b.events = nil
	_, _ = update(s, "api", set("iperf.duration", "x"))
	if len(b.events) != 1 || b.events[0].Kind != "config_invalid" || b.events[0].Severity != "warn" {
		t.Fatalf("refusal gave %+v", b.events)
	}
}

func eventEqual(a, b Event) bool {
	return a.Kind == b.Kind && a.Channel == b.Channel && a.Severity == b.Severity && slices.Equal(a.Keys, b.Keys)
}

// TestAccessKeyWriters (O-F04-157): web.auth_enabled, collector.allow_remote_control and
// collector.share_diagnostics are written from api and cli only; the bot, a boot copy and a USB
// import are refused and write nothing.
func TestAccessKeyWriters(t *testing.T) {
	const start = "[web]\nport = 8080\n"
	b := newBed(t)
	b.write(start)
	s := b.open()
	keys := map[string]string{"web.auth_enabled": "false", "collector.allow_remote_control": "true",
		"collector.share_diagnostics": "true"}
	for key, v := range keys {
		if _, err := update(s, "bot", set(key, v)); codeOf(err) != codeWriter {
			t.Errorf("%s from bot: %v", key, err)
		}
		sec, k, _ := strings.Cut(key, ".")
		for _, ch := range []string{"bootcopy", "usb"} {
			before := b.read()
			res, err := s.ImportPartial(t.Context(), []byte("["+sec+"]\n"+k+" = "+v+"\n"), ch)
			if err != nil || len(res.Refused) != 1 || res.Refused[0].Code != codeWriter || b.read() != before {
				t.Errorf("%s from %s: %+v %v", key, ch, res, err)
			}
		}
		for _, ch := range []string{"api", "cli"} {
			if _, err := update(s, ch, set(key, v)); err != nil {
				t.Errorf("%s from %s: %v", key, ch, err)
			}
		}
	}
	if s.Snapshot() == nil {
		t.Fatal("no snapshot")
	}
}
