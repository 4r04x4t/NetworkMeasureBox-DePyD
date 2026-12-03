//go:build !router

package report

import (
	"testing"
	"time"
)

func TestParseWindow(t *testing.T) {
	for s, want := range map[string]time.Duration{"1h": time.Hour, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "31d": 31 * 24 * time.Hour} {
		if d, ok := ParseWindow(s, MaxWebWindow); !ok || d != want {
			t.Errorf("%s: %v %v", s, d, ok)
		}
	}
	for _, s := range []string{"", "0h", "32d", "1.5h", "-1h", "nan", "24", "10000d", "1w", "01h"} {
		if _, ok := ParseWindow(s, MaxWebWindow); ok {
			t.Errorf("%s accepted", s)
		}
	}
}

func TestFileName(t *testing.T) {
	start := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC).UnixMilli()
	if got := FileName("box-1", start, start+3_600_000, "de"); got != "nmb-dossier_box-1_20261203T0000Z_20261203T0100Z_de.html" {
		t.Fatal(got)
	}
	if got := FileName("../x y", start, start, "en"); got != "nmb-dossier_20261203T0000Z_20261203T0000Z_en.html" {
		t.Fatal(got)
	}
}
