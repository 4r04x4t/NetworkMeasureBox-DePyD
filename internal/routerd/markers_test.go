package routerd

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/testbed/tier"
)

// markerCase is one row of TestMarkerTable: the files an earlier run left, and what the next
// start must say.
type markerCase struct {
	name        string
	run, starts string
	reason      string
	count, uncl float64
}

func markerCases() []markerCase {
	boot, other := bootOf(1), bootOf(2)
	run := func(boot, tail string) string {
		return `{"format":"nmb-run/1","boot":"` + boot + `","pid":7,"started_ts":1795168000000` + tail + `}`
	}
	// The counters name the start that counted last: the one of the run marker above.
	startsOf := func(boot string, n, unclean, pid string) string {
		return `{"format":"nmb-starts/1","boot":"` + boot + `","starts":` + n + `,"unclean":` + unclean + `,"pid":` + pid + `,"started_ts":1795168000000}`
	}
	starts := func(boot string, n, unclean string) string { return startsOf(boot, n, unclean, "7") }
	clean := `,"stopped_ts":1795168001000,"stop":"clean"`
	return []markerCase{
		{"no marker", "", "", "unknown", 1, 0},
		{"clean stop, same boot", run(boot, clean), starts(boot, "4", "1"), "clean", 5, 1},
		{"no clean stop, same boot", run(boot, ""), starts(boot, "4", "1"), "unknown", 5, 2},
		{"clean stop, another boot", run(other, clean), starts(other, "9", "3"), "unknown", 1, 0},
		{"no clean stop, another boot", run(other, ""), starts(other, "9", "3"), "unknown", 1, 0},
		{"clean marker without a boot id", `{"format":"nmb-run/1","pid":7,"started_ts":1,"stop":"clean"}`, starts(boot, "2", "0"), "unknown", 3, 1},
		{"run marker missing, counters there", "", starts(boot, "2", "0"), "unknown", 3, 1},
		{"run marker damaged", `{"format":"nmb-run/1","boot":"` + boot + `","pid":7,`, starts(boot, "2", "0"), "unknown", 3, 1},
		{"run marker of another format", strings.Replace(run(boot, clean), "nmb-run/1", "nmb-run/2", 1), starts(boot, "2", "0"), "unknown", 3, 1},
		{"run marker with another stop word", run(boot, `,"stop":"crash"`), starts(boot, "2", "0"), "unknown", 3, 1},
		{"run marker with a duplicate member", run(boot, clean+`,"stop":"clean"`), starts(boot, "2", "0"), "unknown", 3, 1},
		{"run marker oversized", run(boot, clean) + strings.Repeat(" ", markerMaxBytes), starts(boot, "2", "0"), "unknown", 3, 1},
		{"clean marker of an older run than the counted one", run(boot, clean), startsOf(boot, "4", "1", "8"), "unknown", 5, 2},
		{"counters that name no start", run(boot, clean), `{"format":"nmb-starts/1","boot":"` + boot + `","starts":4,"unclean":1}`, "unknown", 5, 2},
		{"counters of a start without a boot id", run(boot, clean), `{"format":"nmb-starts/1"}`, "clean", 1, 0},
		{"counters damaged", run(boot, clean), `not json`, "clean", 1, 0},
		{"counters with more unclean runs than starts", run(boot, clean), starts(boot, "2", "2"), "clean", 1, 0},
		{"counters with a float", run(boot, clean), starts(boot, "2.5", "0"), "clean", 1, 0},
		{"counters above 2^53", run(boot, clean), starts(boot, "9007199254740993", "0"), "clean", 1, 0},
		{"counters with a bad boot id", run(boot, clean), starts("XYZ", "2", "0"), "clean", 1, 0},
	}
}

// plant writes a file into the daemon's folder as an earlier run (or something else) left it.
func (b *bed) plant(name, text string) {
	b.t.Helper()
	writeFile(b.t, filepath.Join(b.dir, name), text, markerMode)
}

// B-R11: the restart reason is clean only for a clean marker of the same boot and unknown in
// every other case (never first_start, power_loss, killed, oom or crash: those would be
// guesses); the counters go on only inside one boot; a damaged file is absent, never a crash.
func TestMarkerTable(t *testing.T) {
	boot := bootOf(1)
	cases := markerCases()
	for _, c := range cases {
		b := newBed(t)
		if c.run != "" {
			b.plant(runName, c.run)
		}
		if c.starts != "" {
			b.plant(startsName, c.starts)
		}
		if code := b.runOnce(); code != ExitOK {
			t.Fatalf("%s: exit %d", c.name, code)
		}
		got := values(t, lineOf(t, b.lines(), "component_start"))
		want := map[string]any{"reason": c.reason, "starts": c.count, "unclean": c.uncl}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: component_start %v, want %v", c.name, got, want)
		}
		file := b.readMarker(startsName)
		if file["starts"] != c.count || file["unclean"] != c.uncl || file["boot"] != boot {
			t.Errorf("%s: starts.json %v", c.name, file)
		}
	}
}

// B-R11: a link at a marker's name is not followed: the marker is absent, and the write puts a
// real file in its place without touching the link's target.
func TestMarkerLinkNotFollowed(t *testing.T) {
	b := newBed(t)
	target := filepath.Join(filepath.Dir(b.root), "victim")
	text := `{"format":"nmb-run/1","boot":"` + bootOf(1) + `","pid":7,"started_ts":1,"stop":"clean"}`
	writeFile(t, target, text, markerMode)
	if err := os.Symlink(target, filepath.Join(b.dir, runName)); err != nil {
		t.Fatal(err)
	}
	if code := b.runOnce(); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	if got := values(t, lineOf(t, b.lines(), "component_start"))["reason"]; got != "unknown" {
		t.Errorf("reason %v: the link was followed", got)
	}
	if data := readFile(t, target); string(data) != text {
		t.Errorf("the link's target changed: %q", data)
	}
	if info, err := os.Lstat(filepath.Join(b.dir, runName)); err != nil || !info.Mode().IsRegular() {
		t.Errorf("run.json is not a regular file after the start: %v, %v", info, err)
	}
}

// B-R11: a run of clean stops, runs cut short and a new boot, through the real files.
func TestStartsAcrossRuns(t *testing.T) {
	b := newBed(t)
	want := []map[string]any{
		{"reason": "unknown", "starts": float64(1), "unclean": float64(0)}, // first start of the boot
		{"reason": "clean", "starts": float64(2), "unclean": float64(0)},   // after a clean stop
		{"reason": "clean", "starts": float64(3), "unclean": float64(0)},   // this run is cut short
		{"reason": "unknown", "starts": float64(4), "unclean": float64(1)}, // after the cut run
		{"reason": "clean", "starts": float64(5), "unclean": float64(1)},
		{"reason": "unknown", "starts": float64(1), "unclean": float64(0)}, // a new boot
	}
	for i := range want {
		switch i {
		case 2:
			b.cutShort()
		case 5:
			b.clk.NewBoot(time.Minute)
			b.runOnce()
		default:
			b.runOnce()
		}
	}
	var got []map[string]any
	for _, l := range b.lines() {
		if l["event"] == "component_start" {
			got = append(got, values(t, l))
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("component_start lines:\n got %v\nwant %v", got, want)
	}
}

// cutShort is a run that ends without a stop: the daemon body panics once it is started, so
// the start markers are written and the clean marker is not (what a kill leaves behind).
func (b *bed) cutShort() {
	b.t.Helper()
	d := b.deps()
	d.Clock = panicClock{Clock: b.clk, value: "cut short"}
	if code := b.wait(b.launch(d)); code != ExitPanic {
		b.t.Fatalf("the cut run: exit %d", code)
	}
}

// leaveTemp makes the next writes fail at the rename and at the removal of the temporary file,
// as a power cut between create and rename leaves it.
func (r *recOps) leaveTemp(on bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if on {
		r.fail["renameat"], r.fail["unlinkat"] = syscall.EIO, syscall.EIO
		return
	}
	delete(r.fail, "renameat")
	delete(r.fail, "unlinkat")
}

// B-R10 (KF-0250, KF-0258): after 1,000 starts, half of them cut short and every tenth leaving
// its temporary files behind, the folder holds the two markers, the control socket and at most
// the temporary files of the last start, together at most 8 KiB: nothing grows with restarts.
func TestThousandStartsDoNotGrow(t *testing.T) {
	const runs, maxBytes = 1000, 8 << 10
	b := newBed(t)
	// With the control socket a start costs more than it did (a thread, a socket, a server):
	// a thousand of them under qemu-user take longer than the limit of one wait, so no line
	// is waited for (quickRun) and the test has its own hang limit.
	b.hung = tier.RealDeadline(t, manyRunsLimit).Done()
	rec := newRecOps()
	rec.noSync = true
	b.ops = rec
	worst := int64(0)
	for i := 0; i < runs; i++ {
		rec.leaveTemp(i%10 == 9)
		if i%2 == 1 {
			b.cutShort()
		} else if code := b.quickRun(b.deps()); code != ExitOK {
			t.Fatalf("run %d: exit %d", i, code)
		}
		b.out.reset()
		if i%50 == 49 || i == runs-1 {
			worst = max(worst, b.folderBytes(5))
		}
	}
	if worst > maxBytes {
		t.Fatalf("%d bytes in the run folder, want at most %d", worst, maxBytes)
	}
	rec.leaveTemp(false)
	b.quickRun(b.deps())
	if n := b.folderBytes(3); n > 2*markerMaxBytes {
		t.Fatalf("%d bytes after a start that could sweep", n)
	}
	// The starts whose starts.json could not be replaced (every tenth) are not counted: the
	// file kept its old content, and nothing else remembers them.
	got := values(t, lineOf(t, b.lines(), "component_start"))
	if want := float64(runs + 1 - runs/10); got["starts"] != want {
		t.Fatalf("starts %v after %d starts, want %v", got["starts"], runs+1, want)
	}
}

// folderBytes sums the sizes of the entries of the daemon's folder; more than maxEntries
// entries, or a name that is not of brief 3.4, fails the test.
func (b *bed) folderBytes(maxEntries int) int64 {
	b.t.Helper()
	entries, err := os.ReadDir(b.dir)
	if err != nil {
		b.t.Fatal(err)
	}
	if len(entries) > maxEntries {
		b.t.Fatalf("%d entries in the run folder, want at most %d: %v", len(entries), maxEntries, entries)
	}
	total := int64(0)
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !allowedName.MatchString(e.Name()) {
			b.t.Fatalf("entry %q: %v", e.Name(), err)
		}
		total += info.Size()
	}
	return total
}

// B-R12: a marker that cannot be written (ENOSPC, EROFS, EIO at each step of the write) does
// not stop the daemon: it starts, runs and stops with exit code 0, writes one
// run_write_failed line per file, and does not try again however long it runs.
func TestWriteFailuresDegradeWithoutALoop(t *testing.T) {
	for _, call := range []string{"openat", "write", "fchown", "fchmod", "fsync", "renameat"} {
		for _, errno := range []syscall.Errno{syscall.ENOSPC, syscall.EROFS, syscall.EIO} {
			writeFailureCase(t, call, errno)
		}
	}
}

// writeFailureCase is one run in which every marker write fails at one call with one error.
func writeFailureCase(t *testing.T, call string, errno syscall.Errno) {
	t.Helper()
	b := newBed(t)
	rec := newRecOps()
	rec.fail[call] = errno
	b.ops = rec
	done := b.start()
	b.clk.Advance(10 * time.Minute)
	code := b.stop(done, syscall.SIGTERM)
	name := call + " " + errno.Error()
	if code != ExitOK {
		t.Errorf("%s: exit %d, want 0 (the daemon goes on)", name, code)
	}
	if rec.creates != 3 {
		t.Errorf("%s: %d write attempts, want 3 (run and starts at the start, run at the stop)", name, rec.creates)
	}
	var files []any
	for _, l := range b.lines() {
		if l["event"] == "run_write_failed" {
			files = append(files, values(t, l)["file"])
		}
	}
	if !reflect.DeepEqual(files, []any{"starts", "run", "run"}) {
		t.Errorf("%s: run_write_failed lines for %v, want starts, run, run", name, files)
	}
	if got := values(t, lineOf(t, b.lines(), "component_stop"))["write_failures"]; got != float64(3) {
		t.Errorf("%s: write_failures %v", name, got)
	}
	// One entry may be there: the control socket, which is no marker and has no bytes.
	if n := b.folderBytes(1); n != 0 {
		t.Errorf("%s: %d bytes left by failed writes", name, n)
	}
}

var _ clock.Clock = panicClock{}
