//go:build nmbprobe && !router

package fulld

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/probe/engine"
	"nmb/internal/probe/minute"
	"nmb/internal/probe/sock"
	"nmb/internal/routerd"
	"nmb/internal/sandbox"
)

// The daemon body with the full profile's parts (REQ-RM-0001, measuring part; brief P-10a 7).
// Only a build with the tag nmbprobe can enter the body without the proof of the seccomp filter
// (routerd.RunUnfiltered), and internal/sandbox has no allow list for amd64, arm64 or arm yet
// (P-10a-1), so these tests carry that tag; without it the package's other tests run.
// The bed is in bed_probe_test.go, its clock in clock_probe_test.go; tools/general/build.sh runs
// these tests (general:test-probe).

// minuteRows are the rows of a minute file by target, after its header.
func minuteRows(t *testing.T, path string) map[string][][]string {
	t.Helper()
	raw, err := os.ReadFile(path) // #nosec G304 -- a file of the test's own folder
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if lines[0] != minute.Header {
		t.Fatalf("%s starts with %q, want the header %q", filepath.Base(path), lines[0], minute.Header)
	}
	rows := map[string][][]string{}
	for _, l := range lines[1:] {
		f := strings.Fields(l)
		if len(f) < 9 {
			t.Fatalf("row %q", l)
		}
		rows[f[1]] = append(rows[f[1]], f)
	}
	return rows
}

// REQ-RM-0001 (measuring part), REQ-AR-0048 (TestFullDaemonMeasures, brief 7): the daemon body
// with the full profile's Deps pings the four default targets, and after two minutes the minute
// file of the run folder is republished with the rows of every target, the state folder holds the
// same rows in the hour's file with mode 0600, the control socket and the markers are in the run
// folder, the web port stayed closed (no login), and the stop is clean. The second minute is a
// whole one: 120 requests to each target at 500 ms, none lost, every reply after the fake's 20 ms.
func TestFullDaemonMeasures(t *testing.T) {
	b := newFullBed(t)
	done := b.launch()
	b.advance(2*time.Minute+5*time.Second, 10*time.Millisecond)
	run, state := filepath.Join(b.p.RunRoot, folderName), filepath.Join(b.p.StateRoot, folderName)
	hour := filepath.Join(state, "pm-20261120T10.txt")
	b.waitFor("both minutes in the run folder and the state folder", func() bool {
		ram, err1 := os.ReadFile(filepath.Join(run, "probe.txt")) // #nosec G304 -- the test's folder
		disk, err2 := os.ReadFile(hour)                           // #nosec G304 -- the test's folder
		return err1 == nil && err2 == nil && strings.Count(string(ram), "\n") >= 9 && bytes.Equal(ram, disk)
	})
	rows := minuteRows(t, hour)
	if len(rows) != len(Targets()) {
		t.Fatalf("rows of %d targets, want %d: %v", len(rows), len(Targets()), rows)
	}
	for _, target := range Targets() {
		checkWholeMinute(t, target.String(), rows[target.String()])
	}
	if t.Failed() {
		_, _, d := b.record()
		t.Logf("the engine's counters: skipped %v late %v dropped %v foreign %v duplicate %v", d["probe_ticks_skipped"], d["probe_late"],
			d["probe_dropped"], d["probe_foreign"], d["probe_duplicate"])
	}
	if st, err := os.Stat(hour); err != nil || st.Mode().Perm() != stateFileMode {
		t.Errorf("the hour file: %v, mode %v, want %o", err, st.Mode().Perm(), stateFileMode)
	}
	recState, codes, details := b.recordWhen("ok and where the minutes go", func(st any, _ []string, d map[string]any) bool {
		return st == "ok" && d["probe_store"] != nil
	})
	if recState != "ok" || len(codes) != 0 {
		t.Errorf("the record before the stop: state %v, errors %v", recState, codes)
	}
	for _, name := range []string{"probe_store", "outage_store", "results_store", "usage_store"} {
		if details[name] != StoreCode {
			t.Errorf("%s is %v, want %q (a folder of the disk is no USB stick)", name, details[name], StoreCode)
		}
	}
	if code := b.halt(done); code != routerd.ExitOK {
		t.Fatalf("exit %d (stderr %s)", code, b.errOut.String())
	}
	b.checkLinesAndStop(run)
}

// Brief 6 (run-time detection) and verifier finding F1: when the kernel does not give the
// daemon's group the datagram ICMP socket (net.ipv4.ping_group_range does not hold it), the
// daemon keeps running and says so clearly: the record is degraded with the error
// probe_unavailable and probe: icmp_not_permitted, one warning line names the reason, no minute
// is written, and the stop is clean.
func TestFullDaemonWithoutPingRange(t *testing.T) {
	b := newFullBed(t)
	b.openErr = errors.Join(sock.ErrNotPermitted, syscall.EACCES)
	done := b.launch()
	b.advance(10*time.Second, 10*time.Millisecond)
	state, codes, details := b.recordWhen("the refused socket", func(_ any, c []string, d map[string]any) bool {
		return len(c) == 1 && d["probe"] != nil
	})
	if state != "degraded" || strings.Join(codes, " ") != "probe_unavailable" || details["probe"] != engine.ReasonNotPermitted {
		t.Fatalf("state %v, errors %v, probe %v", state, codes, details["probe"])
	}
	if code := b.halt(done); code != routerd.ExitOK {
		t.Fatalf("exit %d", code)
	}
	out := b.out.String()
	if !strings.Contains(out, `"event":"probe_unavailable"`) || !strings.Contains(out, `"reason":"`+engine.ReasonNotPermitted+`"`) ||
		!strings.Contains(out, `"event":"component_stop"`) {
		t.Errorf("the daemon's lines:\n%s", out)
	}
	if b.r.sends.Load() != 0 {
		t.Errorf("%d requests without a socket", b.r.sends.Load())
	}
	if entries, err := os.ReadDir(filepath.Join(b.p.StateRoot, folderName)); err != nil || containsMinutes(entries) {
		t.Errorf("minute files without a socket: %v, %v", entries, err)
	}
}

// containsMinutes: a minute file is among the entries.
func containsMinutes(entries []os.DirEntry) bool {
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "pm-") {
			return true
		}
	}
	return false
}

// Verifier finding F10: with a state folder the daemon may not use (here mode 0755: not the
// daemon's alone) it goes on measuring into the run folder, writes nothing into that folder, and
// says so: the record is degraded and its errors name the three stores that are not on the
// disk. It does not say ok with no error.
func TestFullDaemonSaysARefusedStateFolder(t *testing.T) {
	b := newFullBed(t)
	state := filepath.Join(b.p.StateRoot, folderName)
	if err := os.Chmod(state, 0o755); err != nil { // #nosec G302 -- the wrong mode is the test
		t.Fatal(err)
	}
	done := b.launch()
	// the minute 10:00 is written some seconds after its end, and the record is renewed at a tick
	b.advance(70*time.Second, 10*time.Millisecond)
	st, codes, details := b.recordWhen("the three stores", func(_ any, c []string, _ map[string]any) bool {
		return strings.Join(c, " ") == "outage_store_unavailable probe_store_unavailable results_store_unavailable"
	})
	want := "outage_store_unavailable probe_store_unavailable results_store_unavailable"
	if st != "degraded" || strings.Join(codes, " ") != want {
		t.Fatalf("state %v, errors %v; want degraded with %s", st, codes, want)
	}
	if details["probe_store"] != "ram" || details["outage_store"] != "memory" || details["probe"] != "ok" {
		t.Fatalf("details %v", details)
	}
	if code := b.halt(done); code != routerd.ExitOK {
		t.Fatalf("exit %d", code)
	}
	if entries, err := os.ReadDir(state); err != nil || len(entries) != 0 {
		t.Fatalf("the refused folder was written to: %v, %v", entries, err)
	}
	if _, err := os.Stat(filepath.Join(b.p.RunRoot, folderName, "probe.txt")); err != nil {
		t.Fatalf("no minute file in the run folder: %v", err)
	}
}

// checkLinesAndStop: the daemon's lines show the start, the probe and the clean stop, the web
// port stayed closed, the run marker says clean and the echo socket is closed.
func (b *fullBed) checkLinesAndStop(run string) {
	t := b.t
	t.Helper()
	out := b.out.String()
	for _, want := range []string{`"event":"sandbox_state"`, `"state":"unsupported"`, `"event":"status_listen_ok"`,
		`"values":{"targets":4,"interval_ms":500}`, `"event":"probe_socket_open"`, `"event":"probe_first_minute"`, `"event":"component_stop"`} {
		if !strings.Contains(out, want) {
			t.Errorf("no %s in the daemon's lines:\n%s", want, out)
		}
	}
	if strings.Contains(out, `"event":"web_listen`) || strings.Contains(out, `"stop_cut"`) {
		t.Errorf("the web port was opened without a login, or the stop was cut:\n%s", out)
	}
	marker, err := os.ReadFile(filepath.Join(run, "run.json")) // #nosec G304 -- the test's folder
	if err != nil || !strings.Contains(string(marker), `"stop":"clean"`) {
		t.Errorf("run marker %q, %v", marker, err)
	}
	if !b.r.Closed() {
		t.Errorf("the echo socket was not closed at the stop:\n%s", out[max(0, len(out)-1500):])
	}
}

// checkWholeMinute: the target's second row is the whole minute 10:01: 120 sent, none lost, and
// the fake's 20 ms as the least, median and greatest round trip.
func checkWholeMinute(t *testing.T, target string, rows [][]string) {
	t.Helper()
	const minuteStart = 1795168860 // 2026-11-20T10:01:00Z
	if len(rows) < 2 {
		t.Fatalf("%s: %d rows, want the first two minutes", target, len(rows))
	}
	r := rows[1]
	want := []string{strconv.Itoa(minuteStart), target, "120", "0", "0", "0", "0", "0", "20000", "20000", "20000", "20000"}
	if strings.Join(r[:len(want)], " ") != strings.Join(want, " ") {
		t.Errorf("%s: second minute %v, want it to begin %v", target, r, want)
	}
}

// REQ-RM-0001, run_dir_refused (brief 6, run-time detection): a run folder that is not the
// daemon's own with mode 0750 is refused with one line and exit code 1, and nothing is measured
// or written to the state folder.
func TestFullDaemonRefusesAForeignRunFolder(t *testing.T) {
	b := newFullBed(t)
	run := filepath.Join(b.p.RunRoot, folderName)
	if err := os.Chmod(run, 0o755); err != nil { // #nosec G302 -- the wrong mode is the test
		t.Fatal(err)
	}
	if code := routerd.RunUnfiltered(sandbox.Unsupported, b.deps()); code != routerd.ExitFailure {
		t.Fatalf("exit %d", code)
	}
	if got := b.errOut.String(); !strings.Contains(got, "run_dir_refused") || b.out.String() != "" {
		t.Fatalf("stderr %q, stdout %q", got, b.out.String())
	}
	entries, err := os.ReadDir(filepath.Join(b.p.StateRoot, folderName))
	if err != nil || len(entries) != 0 || b.r.sends.Load() != 0 {
		t.Fatalf("state folder %v (%v), requests %d", entries, err, b.r.sends.Load())
	}
}
