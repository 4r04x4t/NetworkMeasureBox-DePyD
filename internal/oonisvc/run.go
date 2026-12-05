//go:build !router

package oonisvc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/ooni"
)

// A run's bounds: the whole run (brief M-13 3: 2 h), the websites test over OONI's own list
// (miniooni --max-runtime), and the report files kept (oldest removed first).
const (
	runBound      = 2 * time.Hour
	listRuntime   = 30 * time.Minute
	reportsKeep   = 200
	reportMode    = 0o640 // group nmbd reads (the unit's Group=)
	refusedBusy   = "busy"
	refusedNoProg = "no_program"
)

// Starter starts the verified program (the open file) with args and waits; the exit code, or
// -1 when it did not start or did not exit by itself.
type Starter func(ctx context.Context, prog *os.File, args []string) int

// Runner runs miniooni, one run at a time.
type Runner struct {
	Program *Program
	Reports string // the reports folder
	Home    string // miniooni's --home
	Clock   clock.Clock
	Start   Starter
	Logf    func(code string)

	mu      sync.Mutex
	running string
	last    string
	stop    context.CancelFunc
}

// Stop ends the run in progress (the consent was withdrawn); its record says cancelled.
func (r *Runner) Stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stop != nil {
		r.stop()
	}
}

// State is the id of the run in progress and of the last one started.
func (r *Runner) State() (string, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.running, r.last
}

// Begin starts a checked run request in the background: its id, or a refusal code (busy: a run
// is in progress; no_program: the program is not the pinned one). The decision is taken under
// one lock, so the web and the schedule cannot start two runs.
func (r *Runner) Begin(ctx context.Context, req Request) (string, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running != "" {
		return "", refusedBusy
	}
	if st, _ := r.Program.State(); st != ProgramReady {
		return "", refusedNoProg
	}
	start := r.Clock.Wall()
	id := ooni.RunID(start)
	if id == r.last {
		return "", refusedBusy // one run per second at most: the id is the file name
	}
	r.running, r.last = id, id
	cctx, stop := context.WithCancel(ctx)
	r.stop = stop
	go r.run(cctx, req, id, start)
	return id, ""
}

func (r *Runner) run(ctx context.Context, req Request, id string, start time.Time) {
	rctx, cancel := r.Clock.WithTimeout(ctx, runBound)
	defer cancel()
	outcome := ooni.RunOK
	for _, g := range req.Groups {
		exps, _ := ooni.Experiments(g)
		for _, e := range exps {
			if rctx.Err() != nil {
				break
			}
			if !r.one(rctx, req, id, e) && outcome == ooni.RunOK {
				outcome = ooni.RunFailed
			}
		}
	}
	switch {
	case ctx.Err() != nil:
		outcome = ooni.RunCancelled
	case rctx.Err() != nil:
		outcome = ooni.RunTimeout
	}
	r.finish(ooni.Run{ID: id, Groups: req.Groups, Target: req.URL != "", Upload: req.Upload, Outcome: outcome,
		Started: start.UTC().Format(time.RFC3339), Ended: r.Clock.Wall().UTC().Format(time.RFC3339), Version: ooni.PinnedVersion})
}

// one runs one experiment through the open, hash-checked file; false: it did not exit 0.
func (r *Runner) one(ctx context.Context, req Request, id, exp string) bool {
	f, err := ooni.OpenVerified(r.Program.path(), r.Program.Asset)
	if err != nil {
		r.Logf("ooni_svc_run_no_program")
		return false
	}
	defer func() { _ = f.Close() }()
	out := filepath.Join(r.Reports, ooni.ReportName(id, exp))
	code := r.Start(ctx, f, Args(r.Home, out, exp, req.URL, req.Upload))
	if err := os.Chmod(out, reportMode); err != nil && !os.IsNotExist(err) { // #nosec G302 -- reportMode lets nmbd's group read the report (component contract)
		r.Logf("ooni_svc_report_mode")
	}
	r.Logf("ooni_svc_ran " + exp + " exit=" + strconv.Itoa(code))
	return code == 0
}

// Args is miniooni's argument list: --yes (the owner accepted OONI's risks on the page; nmbd
// asks only then), -n unless the owner consented to uploading, its home, the report file, the
// experiment, and for web_connectivity the owner's URL or a bound on OONI's own list.
func Args(home, out, exp, url string, upload bool) []string {
	a := []string{"--yes", "--home", home, "-o", out}
	if !upload {
		a = append(a, "-n")
	}
	a = append(a, exp)
	if exp == "web_connectivity" {
		if url != "" {
			return append(a, "-i", url)
		}
		a = append(a, "--max-runtime", strconv.Itoa(int(listRuntime/time.Second)))
	}
	return a
}

func (r *Runner) finish(run ooni.Run) {
	b, _ := json.Marshal(run) // plain types
	path := filepath.Join(r.Reports, ooni.RunName(run.ID))
	if err := os.WriteFile(path, b, reportMode); err != nil { // #nosec G306 -- reportMode lets nmbd's group read the record (component contract)
		r.Logf("ooni_svc_run_record_failed")
	} else {
		_ = os.Chmod(path, reportMode) // #nosec G302 -- reportMode lets nmbd's group read the record; the unit's UMask would narrow it
	}
	r.prune()
	r.mu.Lock()
	r.running = ""
	if r.stop != nil {
		r.stop()
		r.stop = nil
	}
	r.mu.Unlock()
	r.Logf("ooni_svc_run_" + run.Outcome)
}

// prune removes the oldest files above reportsKeep (names start with the run id: sorted by age).
func (r *Runner) prune() {
	ents, err := os.ReadDir(r.Reports)
	if err != nil {
		return
	}
	var names []string
	for _, e := range ents {
		if e.Type().IsRegular() && (strings.HasSuffix(e.Name(), ".jsonl") || strings.HasSuffix(e.Name(), ".json")) {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	for len(names) > reportsKeep {
		_ = os.Remove(filepath.Join(r.Reports, names[0]))
		names = names[1:]
	}
}
