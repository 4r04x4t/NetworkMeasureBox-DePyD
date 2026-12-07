package routerd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/internal/speed/runner"
	"nmb/internal/statefile"
	tclock "nmb/internal/testbed/clock"
)

// fakeAskRunner is the runner as the request file sees it.
type fakeAskRunner struct {
	submits, stops int
	err            error
	view           runner.JobView
}

func (f *fakeAskRunner) Submit() (int64, bool, error) {
	f.submits++
	if f.err != nil {
		return 0, false, f.err
	}
	return f.view.ID, false, nil
}

func (f *fakeAskRunner) Job(id int64) (runner.JobView, bool) { return f.view, id == f.view.ID }

func (f *fakeAskRunner) Stop(int64) []int64 { f.stops++; return []int64{f.view.ID} }

// askFileDaemon is a daemon with a run folder of the test's own and a request owner of the test's uid.
func askFileDaemon(t *testing.T) (*daemon, string) {
	t.Helper()
	folder := t.TempDir()
	uid := uint32(os.Getuid()) // #nosec G115 -- a uid fits
	dir, err := statefile.OpenRoot("RUN", folder, statefile.DirRule{UID: uid, GID: statefile.AnyGroup})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dir.Close() })
	clk := tclock.New(testStart(), nil)
	l, _ := testLogger(t, clk, nil)
	dm := &daemon{clock: clk, dir: dir, log: l, rule: statefile.FileRule{UID: uid, GID: statefile.AnyGroup, Mode: markerMode, MaxBytes: markerMaxBytes}}
	dm.ask.owner = uid
	return dm, folder
}

func writeAsk(t *testing.T, folder, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(folder, askName), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readAnswer(t *testing.T, folder string) askAnswer {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(folder, answerName)) // #nosec G304 -- the test's folder
	if err != nil {
		t.Fatal(err)
	}
	var a askAnswer
	if err := json.Unmarshal(b, &a); err != nil {
		t.Fatal(err)
	}
	return a
}

// A run request starts one person's job, is removed, and the answer follows the job to its end.
func TestSpeedAskRunFollowsJob(t *testing.T) {
	dm, folder := askFileDaemon(t)
	run := &fakeAskRunner{view: runner.JobView{ID: 7, State: jobStateQueued}}
	writeAsk(t, folder, "id=ab12\nverb=run\n")
	dm.askStep(run)
	if _, err := os.Stat(filepath.Join(folder, askName)); !os.IsNotExist(err) {
		t.Fatalf("the request file stayed: %v", err)
	}
	a := readAnswer(t, folder)
	if run.submits != 1 || a.ID != "ab12" || a.Code != askAccepted || a.Job == nil || a.Job.ID != 7 || a.Job.State != jobStateQueued {
		t.Fatalf("answer %+v after %d submits", a, run.submits)
	}
	run.view.State, run.view.Outcome = jobStateDone, "ok"
	dm.askStep(run)
	if a = readAnswer(t, folder); a.Job == nil || a.Job.State != jobStateDone || a.Job.Outcome != "ok" || run.submits != 1 {
		t.Fatalf("done answer %+v", a)
	}
}

// stop stops every job; bad files, a file of another owner and a full queue get their codes.
func TestSpeedAskStopAndRefusals(t *testing.T) {
	dm, folder := askFileDaemon(t)
	run := &fakeAskRunner{view: runner.JobView{ID: 3, State: jobStateRunning}}
	writeAsk(t, folder, "id=x1\nverb=stop\n")
	dm.askStep(run)
	if a := readAnswer(t, folder); a.Code != askStopped || run.stops != 1 || len(a.Stopped) != 1 {
		t.Fatalf("stop answer %+v", a)
	}
	for _, text := range []string{"id=AB\nverb=run\n", "id=a1\nverb=reboot\n", "verb=run\nid=a1\n", "id=a1\nverb=run\nx=1\n",
		"id=" + strings.Repeat("a", 17) + "\nverb=run\n", strings.Repeat("x", askMaxBytes+1)} {
		writeAsk(t, folder, text)
		dm.askStep(run)
		if a := readAnswer(t, folder); a.Code != askBadRequest || run.submits != 0 {
			t.Fatalf("%q: answer %+v, %d submits", text, a, run.submits)
		}
	}
	dm.ask.owner++ // a file of another uid than the one asked for (root in the daemon)
	writeAsk(t, folder, "id=a1\nverb=run\n")
	dm.askStep(run)
	if a := readAnswer(t, folder); a.Code != askBadRequest || run.submits != 0 {
		t.Fatalf("another owner: %+v", a)
	}
	dm.ask.owner--
	run.err = runner.ErrQueueFull
	writeAsk(t, folder, "id=a2\nverb=run\n")
	dm.askStep(run)
	if a := readAnswer(t, folder); a.Code != askBusy || a.ID != "a2" {
		t.Fatalf("queue full: %+v", a)
	}
	if err := os.Symlink(filepath.Join(folder, answerName), filepath.Join(folder, askName)); err != nil {
		t.Fatal(err)
	}
	dm.askStep(run)
	if _, err := os.Lstat(filepath.Join(folder, askName)); !os.IsNotExist(err) {
		t.Fatalf("a link at the request name stayed: %v", err)
	}
}

// A job whose rows do not fit answerMax is answered without them.
func TestSpeedAskLongAnswer(t *testing.T) {
	dm, folder := askFileDaemon(t)
	rows := make([]runner.RowSummary, 400)
	run := &fakeAskRunner{view: runner.JobView{ID: 9, State: jobStateRunning, Rows: rows}}
	writeAsk(t, folder, "id=l1\nverb=run\n")
	dm.askStep(run)
	if a := readAnswer(t, folder); a.Code != askTooLong || a.Job == nil || len(a.Job.Rows) != 0 || a.Job.ID != 9 {
		t.Fatalf("long answer %+v", a)
	}
}
