// Package nmbdctl is the general build's bot link to nmbd's control socket (package S-11g):
// the status record (through nmbdlink, as on the router), the speed test rows (speed.results),
// the outages (probe.outages), and a person's speed test (speed.run, then speed.job). It calls
// nothing else; nmbd's peer table gives the bot's user the component bot, and only these verbs
// name it as a caller in the general build (internal/routerd/botverbs_general.go).
//
// Every answer comes from another user's process and is read into this package's own types
// with bounds: the rows' ids must grow, texts must have a code's form, numbers stay in range.
package nmbdctl

import (
	"context"
	"errors"
	"time"

	"nmb/internal/bot/nmbdlink"
	"nmb/internal/bot/watch"
	"nmb/internal/clock"
	"nmb/internal/ipc"
	"nmb/internal/statefile"
)

// The verbs (internal/speedstore, internal/routerd, internal/speed/runner; a test keeps the
// names equal to theirs).
const (
	VerbResults = "speed.results"
	VerbOutages = "probe.outages"
	VerbRun     = "speed.run_engine"
	VerbJob     = "speed.job"
)

// Bounds of the reading.
const (
	pageRows       = 50
	maxResultPages = 400 // 20,000 rows at the start; afterwards only the new ones are asked
	maxOutagePages = 4
	runTimeout     = 15 * time.Second
	maxCodeBytes   = 32
	maxSafe        = 1<<53 - 1
)

// ErrUnreachable means nmbd's folder or socket could not be opened or nmbd did not answer.
var ErrUnreachable = errors.New("nmbd_unreachable")

// ErrBadAnswer means the answer was not of its form.
var ErrBadAnswer = errors.New("nmbd_bad_answer")

// Link is the link; Folder says where nmbd's run folder is and whose it must be.
type Link struct {
	Clock  clock.Clock
	Folder nmbdlink.Folder
}

// Status asks for nmbd's status record (nmbdlink.Ask).
func (l Link) Status(ctx context.Context) (watch.Snapshot, bool) {
	return nmbdlink.Ask(ctx, l.Clock, l.Folder)
}

// dial opens the checked folder and connects to nmbd's socket for the given verbs.
func (l Link) dial(ctx context.Context, specs []ipc.Spec) (*ipc.Client, error) {
	root, err := statefile.OpenRoot("RUN", l.Folder.Root, l.Folder.RootRule)
	if err != nil {
		return nil, ErrUnreachable
	}
	defer func() { _ = root.Close() }()
	dir, err := root.Sub(l.Folder.Name, l.Folder.Rule)
	if err != nil {
		return nil, ErrUnreachable
	}
	defer func() { _ = dir.Close() }()
	cl, err := ipc.Dial(ctx, l.Clock, ipc.ComponentTarget(dir, l.Folder.Rule.UID), specs)
	if err != nil {
		return nil, ErrUnreachable
	}
	return cl, nil
}

// pageArgs are the arguments of the two paged verbs.
type pageArgs struct {
	AfterID int64 `json:"after_id"`
	Limit   int   `json:"limit"`
}

// Results gives the speed test rows with an id above after, oldest first, at most
// maxResultPages pages.
func (l Link) Results(ctx context.Context, after int64) ([]SpeedRow, error) {
	cl, err := l.dial(ctx, []ipc.Spec{{Name: VerbResults}})
	if err != nil {
		return nil, err
	}
	defer func() { _ = cl.Close() }()
	var out []SpeedRow
	for range maxResultPages {
		var p resultPage
		if err := cl.Call(ctx, VerbResults, pageArgs{AfterID: after, Limit: pageRows}, &p); err != nil {
			return out, callError(err)
		}
		rows, last, ok := p.checked(after)
		if !ok {
			return out, ErrBadAnswer
		}
		out, after = append(out, rows...), last
		if !p.More || len(p.Rows) == 0 {
			return out, nil
		}
	}
	return out, nil
}

// Outages gives the ended outages nmbd keeps, oldest first, and the open one (nil: none).
func (l Link) Outages(ctx context.Context) ([]OutageRow, *OutageRow, error) {
	cl, err := l.dial(ctx, []ipc.Spec{{Name: VerbOutages}})
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = cl.Close() }()
	var rows []OutageRow
	after := int64(0)
	for range maxOutagePages {
		var p outagePage
		if err := cl.Call(ctx, VerbOutages, pageArgs{AfterID: after, Limit: pageRows}, &p); err != nil {
			return nil, nil, callError(err)
		}
		got, last, ok := checkOutages(p.Rows, after)
		if !ok {
			return nil, nil, ErrBadAnswer
		}
		rows, after = append(rows, got...), last
		if !p.More || len(p.Rows) == 0 {
			open, ok := checkOpen(p.Open)
			if !ok {
				return nil, nil, ErrBadAnswer
			}
			return rows, open, nil
		}
	}
	return rows, nil, nil
}

// runSpecs are the runner's verbs as the bot calls them.
func runSpecs() []ipc.Spec {
	return []ipc.Spec{{Name: VerbRun, AnswerTimeout: runTimeout}, {Name: VerbJob, AnswerTimeout: runTimeout}}
}

// Run asks nmbd for a run of engine ("": nmbd's automated engine; "all": every engine) and gives
// the job's id and whether it waits. nmbd admits it like a run from the web page.
func (l Link) Run(ctx context.Context, engine string) (Started, error) {
	cl, err := l.dial(ctx, runSpecs())
	if err != nil {
		return Started{}, err
	}
	defer func() { _ = cl.Close() }()
	var a Started
	if err := cl.Call(ctx, VerbRun, struct {
		Engine string `json:"engine,omitempty"`
	}{Engine: engine}, &a); err != nil {
		return Started{}, callError(err)
	}
	if a.JobID < 1 || a.JobID > maxSafe {
		return Started{}, ErrBadAnswer
	}
	return a, nil
}

// Job asks for one job's state.
func (l Link) Job(ctx context.Context, id int64) (Job, error) {
	cl, err := l.dial(ctx, runSpecs())
	if err != nil {
		return Job{}, err
	}
	defer func() { _ = cl.Close() }()
	var v Job
	if err := cl.Call(ctx, VerbJob, struct {
		JobID int64 `json:"job_id"`
	}{JobID: id}, &v); err != nil {
		return Job{}, callError(err)
	}
	if v.ID != id || !v.checked() {
		return Job{}, ErrBadAnswer
	}
	return v, nil
}

// Refused is nmbd's refusal of a call: its reason code (a code's form, else "refused").
type Refused struct{ Reason string }

func (r *Refused) Error() string { return "nmbd_refused" }

// callError turns an ipc error into ErrUnreachable or a *Refused with nmbd's reason code.
func callError(err error) error {
	var e *ipc.Error
	if !errors.As(err, &e) {
		return ErrUnreachable
	}
	switch e.Code {
	case ipc.CodeRefused, ipc.CodeBusy, ipc.CodeInvalid:
		reason := e.Reason()
		if !watch.Code(reason) {
			reason = string(e.Code)
		}
		return &Refused{Reason: reason}
	}
	return ErrUnreachable
}
