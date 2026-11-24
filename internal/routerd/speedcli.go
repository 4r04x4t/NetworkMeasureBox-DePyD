package routerd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"nmb/internal/clock"
	"nmb/internal/ipc"
	"nmb/internal/sandbox"
	"nmb/internal/speed/runner"
)

// The clients behind "nmbd --speedtest" and "nmbd --speedtest-cancel" (package M-04a, brief
// M-04a R4, R6): the first asks the daemon for a person's run (speed.run), waits for the job's
// end (speed.job, once a second) and prints each of its rows as one JSON line; the second asks
// the daemon to stop the running and the waiting jobs (speed.stop) and prints the answer. They
// trust the answer as --results does: the folder and the socket checked, the answer decoded
// into its type, every line printable ASCII, the waiting bounded.

// The waiting of --speedtest: a job waits at most 600 s for the lock and runs at most 1,800 s,
// so the client gives up after both and a minute more.
const (
	speedPoll     = time.Second
	speedWaitMost = 600*time.Second + 1800*time.Second + time.Minute
)

// Codes of the clients' stderr line.
const (
	codeSpeedUnreachable = "speedtest_unreachable"
	codeSpeedRefused     = "speedtest_refused"
	codeSpeedBadAnswer   = "speedtest_bad_answer"
	codeSpeedNoEnd       = "speedtest_no_end"
)

// SpeedDepsCLI is everything the two clients use.
type SpeedDepsCLI struct {
	Clock  clock.Clock
	Folder Folder
	Out    io.Writer
	Stderr io.Writer
	// Cancel: --speedtest-cancel instead of --speedtest.
	Cancel bool
	// Poll is the time between two questions (0: one second).
	Poll time.Duration
}

// SpeedTest is "nmbd --speedtest" and "--speedtest-cancel": the proof first, as Status.
// --speedtest: ExitOK when every row of the job is ok; --speedtest-cancel: ExitOK when the daemon
// answered; ExitFailure for every other outcome.
func SpeedTest(p sandbox.Proof, d SpeedDepsCLI) int {
	if err := p.Check(); err != nil {
		return RefuseStart(d.Clock, d.Stderr, err)
	}
	return speedBody(d)
}

func speedBody(d SpeedDepsCLI) (code int) {
	defer func() {
		if recover() != nil {
			panicCode(d.Clock, d.Stderr)
			code = ExitPanic
		}
	}()
	if d.Out == nil {
		refuse(d.Clock, d.Stderr, nil, codeBadDeps, "missing dependency")
		return ExitFailure
	}
	if d.Clock == nil {
		d.Clock = clock.New(nil, nil)
	}
	if d.Poll <= 0 {
		d.Poll = speedPoll
	}
	dir, err := d.Folder.handles()
	if err != nil {
		refuse(d.Clock, d.Stderr, nil, codeRunDirRefused, refusalDetail(err))
		return ExitFailure
	}
	defer func() { _ = dir.Close() }()
	ctx := context.Background()
	specs := []ipc.Spec{{Name: runner.VerbRun}, {Name: runner.VerbJob}, {Name: runner.VerbStop}}
	cl, err := ipc.Dial(ctx, d.Clock, ipc.ComponentTarget(dir, d.Folder.Rule.UID), specs)
	if err != nil {
		refuse(d.Clock, d.Stderr, nil, codeSpeedUnreachable, dialCodes(err))
		return ExitFailure
	}
	defer func() { _ = cl.Close() }()
	if d.Cancel {
		return speedCancel(ctx, cl, d)
	}
	return speedRun(ctx, cl, d)
}

// speedCancel asks speed.stop and prints its answer.
func speedCancel(ctx context.Context, cl *ipc.Client, d SpeedDepsCLI) int {
	var a runner.StopAnswer
	if err := cl.Call(ctx, runner.VerbStop, runner.StopArgs{}, &a); err != nil {
		return speedFailed(d, err)
	}
	return printJSON(d, d.Out, a)
}

// speedRun asks for a run and waits for its job's end.
func speedRun(ctx context.Context, cl *ipc.Client, d SpeedDepsCLI) int {
	var run runner.RunAnswer
	if err := cl.Call(ctx, runner.VerbRun, struct{}{}, &run); err != nil {
		return speedFailed(d, err)
	}
	if run.JobID < 1 {
		refuse(d.Clock, d.Stderr, nil, codeSpeedBadAnswer, "")
		return ExitFailure
	}
	for waited := time.Duration(0); waited <= speedWaitMost; waited += d.Poll {
		if err := d.Clock.Sleep(ctx, d.Poll); err != nil {
			break
		}
		var v runner.JobView
		if err := cl.Call(ctx, runner.VerbJob, runner.JobArgs{JobID: run.JobID}, &v); err != nil {
			return speedFailed(d, err)
		}
		if v.ID != run.JobID {
			refuse(d.Clock, d.Stderr, nil, codeSpeedBadAnswer, "")
			return ExitFailure
		}
		if v.State == "done" {
			return printJob(d, v)
		}
	}
	refuse(d.Clock, d.Stderr, nil, codeSpeedNoEnd, "")
	return ExitFailure
}

// printJob prints one line per row of the finished job; ExitOK only when the job's outcome is ok.
func printJob(d SpeedDepsCLI, v runner.JobView) int {
	for _, row := range v.Rows {
		if code := printJSON(d, d.Out, row); code != ExitOK {
			return code
		}
	}
	if v.Outcome != "ok" {
		detail := v.Outcome
		if v.Reason != "" {
			detail += ": " + v.Reason
		}
		refuse(d.Clock, d.Stderr, nil, "speedtest_"+outcomeCode(v.Outcome), cleanCode(detail))
		return ExitFailure
	}
	return ExitOK
}

// outcomeCode keeps an outcome that is not one of the runner's codes out of the stderr line.
func outcomeCode(o string) string {
	switch o {
	case "error", "skipped":
		return o
	}
	return "bad_answer"
}

// cleanCode keeps letters, digits, '_', ':' and ' ' of a code text from the daemon.
func cleanCode(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s) && len(out) < maxValueBytes; i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == ':' || c == ' ' {
			out = append(out, c)
		}
	}
	return string(out)
}

// printJSON prints v to out as one printable-ASCII JSON line.
func printJSON(d SpeedDepsCLI, out io.Writer, v any) int {
	line, err := json.Marshal(v)
	if err != nil {
		refuse(d.Clock, d.Stderr, nil, codeSpeedBadAnswer, "")
		return ExitFailure
	}
	if _, err := out.Write(append(asciiJSON(line), '\n')); err != nil {
		refuse(d.Clock, d.Stderr, nil, codeOutputFailed, "")
		return ExitFailure
	}
	return ExitOK
}

// speedFailed writes the line of a refused or failed call: a refusal with its reason code.
func speedFailed(d SpeedDepsCLI, err error) int {
	var e *ipc.Error
	if errors.As(err, &e) && (e.Code == ipc.CodeRefused || e.Code == ipc.CodeBusy) {
		refuse(d.Clock, d.Stderr, nil, codeSpeedRefused, cleanCode(e.Reason()))
		return ExitFailure
	}
	refuse(d.Clock, d.Stderr, nil, codeSpeedUnreachable, dialCodes(err))
	return ExitFailure
}
