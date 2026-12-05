//go:build !router

package general

import (
	"strings"
	"testing"
)

// G5b: one message when the traffic moves to the backup WAN and one when it is back, in every
// language; a record without the member says nothing; a link name not of a link's form is "-".
func TestFailoverWatch(t *testing.T) {
	var w failoverWatch
	rec := func(state, active string) []byte {
		return []byte(`{"netd_failover_state":"` + state + `","netd_failover_primary":"eth1","netd_failover_active":"` + active + `"}`)
	}
	if n := w.observe([]byte(`{"probe_minute":"x"}`)); n != nil {
		t.Fatalf("no member: %v", n)
	}
	if n := w.observe(rec("standby", "eth1")); n != nil {
		t.Fatalf("standby: %v", n)
	}
	n := w.observe(rec("on_backup", "<b>x"))
	if len(n) != 1 || n[0].key != "wan_failover_firing" || n[0].primary != "eth1" || n[0].active != "-" {
		t.Fatalf("firing: %v", n)
	}
	if n := w.observe(rec("on_backup", "eth2")); n != nil {
		t.Fatalf("still on the backup: %v", n)
	}
	n = w.observe(rec("standby", "eth1"))
	if len(n) != 1 || n[0].key != "wan_failover_resolved" {
		t.Fatalf("resolved: %v", n)
	}
	for _, lang := range []string{"en", "hu", "de", "fr", "uk", "es", "it", "pt", "pt_br", "ro", "zh"} {
		msg := qualityText(qualityTextsOf(lang), "Box", qualityNote{key: "wan_failover_firing", primary: "eth1", active: "eth2"})
		if !strings.Contains(msg, "eth1") || !strings.Contains(msg, "eth2") || strings.Contains(msg, "{") {
			t.Errorf("%s: %q", lang, msg)
		}
	}
	if !DefaultQuality().OnFailover {
		t.Error("the failover alert is off by default")
	}
}
