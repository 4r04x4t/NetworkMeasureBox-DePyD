package routerd

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"nmb/internal/statefile"
	"nmb/internal/testbed/clock"
	"nmb/internal/web/lite"
)

// historyPlace is a data place with the given files (name: content).
func historyPlace(t testing.TB, files map[string]string) DataPlace {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "nmb")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	uid := uint32(os.Getuid()) // #nosec G115 -- a uid
	return DataPlace{Path: dir, Rule: statefile.DirRule{UID: uid, GID: statefile.AnyGroup, Mode: 0o700, Persistent: true},
		File: statefile.FileRule{UID: uid, GID: statefile.AnyGroup, Mode: 0o700, MaxBytes: 16 << 10}}
}

// RTDONE: two targets' minutes are summed per bucket; the round trip is the mean of the answered
// requests; a second part of the hour, a bad line and a minute outside the span count as written.
func TestHistorySumsTargetsPerBucket(t *testing.T) {
	const hour = 1796716800 // 2026-12-08T08:00Z
	place := historyPlace(t, map[string]string{
		"pm-20261208T08.txt": "#nmb-probe-minutes/2\n" +
			"1796716800 1.1.1.1 100 0 0 0 0 0 5000 6000 7000 7000 300 200\n" +
			"1796716800 8.8.8.8 100 50 50 0 0 0 19000 20000 21000 21000 300 200\n" +
			"garbage line\n" +
			"1796716860 1.1.1.1 100 100 100 0 0 0 - - - - - -\n",
		"pm-20261208T08-2.txt": "#nmb-probe-minutes/2\n1796720340 1.1.1.1 10 0 0 0 0 0 9000 9000 9000 9000 0 0\n",
		"pm-20261208T09.txt":   "#nmb-probe-minutes/2\n1796720400 1.1.1.1 10 0 0 0 0 0 1 1 1 1 0 0\n",
	})
	page, err := readHistory(place, hour, 1, 5)
	if err != nil {
		t.Fatal(err)
	}
	want := []lite.HistoryPoint{{hour, 300, 150, (6000*100 + 20000*50) / 150}, {hour + 55*60, 10, 0, 9000}}
	if len(page.Points) != len(want) {
		t.Fatalf("points %v want %v", page.Points, want)
	}
	for i := range want {
		if page.Points[i] != want[i] {
			t.Fatalf("point %d %v want %v", i, page.Points[i], want[i])
		}
	}
}

// No place, no folder and an hour without files are an empty page, not an error.
func TestHistoryEmpty(t *testing.T) {
	for _, place := range []DataPlace{{}, historyPlace(t, nil)} {
		page, err := readHistory(place, 1796716800, 24, 60)
		if err != nil || len(page.Points) != 0 {
			t.Fatalf("%+v %v", page, err)
		}
	}
}

// A second request within historyEvery is busy; after it, it reads again.
func TestHistoryGateBusy(t *testing.T) {
	clk := clock.New(time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC), nil)
	g := &historyGate{clk: clk, data: historyPlace(t, nil)}
	if _, err := g.Page(1796716800, 1, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Page(1796716800, 1, 1); !errors.Is(err, lite.ErrBusy) {
		t.Fatalf("second read: %v", err)
	}
	clk.Advance(historyEvery)
	if _, err := g.Page(1796716800, 1, 1); err != nil {
		t.Fatal(err)
	}
}

// BenchmarkHistoryDay is the cost of one day page (24 hour files, four targets): its bytes per
// read are the history's memory cost on the router (RTDONE).
func BenchmarkHistoryDay(b *testing.B) {
	files := map[string]string{}
	const day = 1796688000 // 2026-12-08T00:00Z
	for h := range int64(24) {
		body := "#nmb-probe-minutes/2\n"
		for m := range int64(60) {
			for _, a := range []string{"1.1.1.1", "8.8.8.8", "9.9.9.9", "185.222.222.222"} {
				body += strconv.FormatInt(day+h*3600+m*60, 10) + " " + a + " 120 0 0 0 0 0 5556 6033 6476 6476 315 205\n"
			}
		}
		files[partName(day/3600+h, 1)] = body
	}
	place := historyPlace(b, files)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := readHistory(place, day, 24, 5); err != nil {
			b.Fatal(err)
		}
	}
}
