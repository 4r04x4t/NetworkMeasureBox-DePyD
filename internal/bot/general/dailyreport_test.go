//go:build !router

package general

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
)

// The daily report (package B11): from 00:05 local time, once a day, given up at 06:00; a start
// after 00:05 does not send that day's.
func TestDailyReportSchedule(t *testing.T) {
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, time.UTC) }
	if reportStartDone(at(3, 0, 4)) != "" || reportStartDone(at(3, 0, 5)) != "2026-12-03" {
		t.Fatal("start")
	}
	for _, tc := range []struct {
		t    time.Time
		done string
		want int
	}{
		{at(3, 0, 4), "", reportWait}, {at(3, 0, 5), "", reportSend}, {at(3, 5, 59), "2026-12-02", reportSend},
		{at(3, 6, 0), "2026-12-02", reportLate}, {at(3, 0, 30), "2026-12-03", reportWait}, {at(4, 0, 5), "2026-12-03", reportSend},
	} {
		if got := reportAction(tc.t, tc.done); got != tc.want {
			t.Errorf("%v done %q: %d, want %d", tc.t, tc.done, got, tc.want)
		}
	}
}

func TestReadDailyReport(t *testing.T) {
	uid := uint32(os.Getuid()) // #nosec G115 -- a uid fits
	for _, tc := range []struct {
		text   string
		on     bool
		source string
	}{
		{"", false, "default"},
		{"[telegram]\ndaily_report = true\n", true, "file"},
		{"[telegram]\ndaily_report = false\n", false, "file"},
		{"[telegram]\ndaily_report = maybe\n", false, "invalid"},
		{"[web]\ndaily_report = true\n", false, "default"},
	} {
		dir := privateDir(t)
		if tc.text != "" {
			if err := os.WriteFile(filepath.Join(dir, speedconf.FileName), []byte(tc.text), 0o644); err != nil { // #nosec G306 -- root's file is world-readable
				t.Fatal(err)
			}
		}
		on, src := ReadDailyReport(speedconf.Source{Folder: dir, Owner: uid})
		if on != tc.on || src != tc.source {
			t.Errorf("%q: %v %s, want %v %s", tc.text, on, src, tc.on, tc.source)
		}
	}
}
