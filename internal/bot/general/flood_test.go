//go:build !router

package general

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// SEC-FLOOD: one message when the alert rises and one when it ends, at most two rises an hour,
// nothing for records without the member or with a bad one; the text names no address.
func TestFloodWatch(t *testing.T) {
	var w floodWatch
	rec := func(alert bool, per int) []byte {
		a := "false"
		if alert {
			a = "true"
		}
		return []byte(`{"netd_flood_alert":` + a + `,"netd_flood_per_min":` + strconv.Itoa(per) + `}`)
	}
	at := time.Duration(0)
	step := func(b []byte) []qualityNote { at += 20 * time.Second; return w.observe(b, at) }
	if n := step([]byte(`{"probe_minute":"x"}`)); n != nil {
		t.Fatalf("no member: %v", n)
	}
	if n := step(rec(false, 10)); n != nil {
		t.Fatalf("quiet: %v", n)
	}
	n := step(rec(true, 90000))
	if len(n) != 1 || n[0].key != "flood_high" || n[0].value != "90000" {
		t.Fatalf("rise: %v", n)
	}
	if n := step(rec(true, 80000)); n != nil {
		t.Fatalf("still on: %v", n)
	}
	if n := step(rec(false, 5)); len(n) != 1 || n[0].key != "flood_ok" {
		t.Fatalf("end: %v", n)
	}
	step(rec(true, 70000))
	step(rec(false, 1))
	if n := step(rec(true, 70000)); n != nil {
		t.Fatalf("a third rise within the hour: %v", n)
	}
	if n := step([]byte(`{"netd_flood_alert":"yes"}`)); n != nil {
		t.Fatalf("bad member: %v", n)
	}
	for _, lang := range []string{"en", "hu", "de", "fr", "uk", "es", "it", "pt", "pt_br", "ro", "zh"} {
		tx := qualityTextsOf(lang)
		if !strings.Contains(tx["flood_high"], "{value}") || tx["flood_ok"] == "" {
			t.Errorf("%s: flood texts %q %q", lang, tx["flood_high"], tx["flood_ok"])
		}
	}
}
