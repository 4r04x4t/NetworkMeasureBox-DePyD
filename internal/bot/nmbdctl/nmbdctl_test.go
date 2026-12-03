package nmbdctl

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"nmb/internal/bot/bottest"
	"nmb/internal/bot/nmbdlink"
	"nmb/internal/ipc"
	"nmb/internal/routerd"
	"nmb/internal/speed/runner"
	"nmb/internal/speedstore"
	"nmb/internal/statefile"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"

	tclock "nmb/internal/testbed/clock"
)

func TestMain(m *testing.M) { host.Main(m) }

const hangLimit = 30 * time.Second

// The verb names are nmbd's.
func TestVerbNames(t *testing.T) {
	bottest.Equal(t, "verbs", []string{VerbResults, VerbOutages, VerbRun, VerbJob},
		[]string{speedstore.VerbResults, routerd.VerbOutages, runner.VerbRun, runner.VerbJob})
}

// answer is a verb that answers with a fixed JSON value, or with an error.
func answer(name string, v any, err error) ipc.Verb {
	return ipc.Verb{Spec: ipc.Spec{Name: name, Callers: ipc.Callers{Components: []string{"bot"}}},
		Handle: func(context.Context, *ipc.Request) (any, error) {
			if err != nil {
				return nil, err
			}
			return json.RawMessage(v.(string)), nil
		}}
}

func start(t *testing.T, verbs ...ipc.Verb) (Link, context.Context) {
	t.Helper()
	clk := tclock.New(bottest.APIDate(), nil)
	run, err := host.Layout(t).Dir(host.RootRun)
	if err != nil {
		t.Fatal(err)
	}
	n, err := bottest.StartNmbdWith(clk, run, map[string]any{"line": "up"}, verbs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(n.Stop)
	f := nmbdlink.Folder{Root: n.Root, RootRule: statefile.DirRule{UID: n.UID, GID: statefile.AnyGroup},
		Name: n.Name, Rule: statefile.DirRule{UID: n.UID, GID: statefile.AnyGroup, Mode: 0o750}}
	return Link{Clock: clk, Folder: f}, tier.RealDeadline(t, hangLimit)
}

// The calls reach nmbd's socket and the answers are read and bounded.
func TestCalls(t *testing.T) {
	l, ctx := start(t,
		answer(VerbResults, `{"rows":[{"id":1,"ts":5,"status":"ok","engine":"ookla","down_bps":7,"up_bps":-1,"loss_pct":101},`+
			`{"id":2,"ts":6,"status":"<b>","engine":"librespeed"}],"more":false}`, nil),
		answer(VerbOutages, `{"rows":[{"id":1,"start_ts":10,"end_ts":20,"duration_ms":10,"cause":"all_targets_lost"}],"more":false,`+
			`"open":{"start_ts":30,"cause":"x y"}}`, nil),
		answer(VerbRun, `{"job_id":3,"queued":true}`, nil),
		answer(VerbJob, `{"job_id":3,"state":"done","outcome":"ok","rows":[{"engine":"ookla","status":"ok","down_bps":9}]}`, nil))
	if s, ok := l.Status(ctx); !ok || s.Line != "up" {
		t.Fatalf("status %+v %v", s, ok)
	}
	rows, err := l.Results(ctx, 0)
	if err != nil || len(rows) != 2 || *rows[0].DownBps != 7 || rows[0].UpBps != nil || rows[0].LossPct != nil || rows[1].Status != "" {
		t.Fatalf("results %+v %v", rows, err)
	}
	out, open, err := l.Outages(ctx)
	if err != nil || len(out) != 1 || open == nil || open.Cause != "" || out[0].Cause != "all_targets_lost" {
		t.Fatalf("outages %+v %+v %v", out, open, err)
	}
	st, err := l.Run(ctx)
	if err != nil || st.JobID != 3 || !st.Queued {
		t.Fatalf("run %+v %v", st, err)
	}
	j, err := l.Job(ctx, 3)
	if err != nil || j.State != JobDone || len(j.Rows) != 1 || *j.Rows[0].DownBps != 9 {
		t.Fatalf("job %+v %v", j, err)
	}
	if _, err := l.Job(ctx, 4); !errors.Is(err, ErrBadAnswer) {
		t.Fatalf("another job's answer: %v", err)
	}
}

// Rows whose ids do not grow are a bad answer; a refusal carries nmbd's reason code.
func TestBadAnswersAndRefusals(t *testing.T) {
	l, ctx := start(t,
		answer(VerbResults, `{"rows":[{"id":2,"ts":1,"status":"ok","engine":"x"},{"id":2,"ts":1,"status":"ok","engine":"x"}],"more":false}`, nil),
		answer(VerbOutages, `{"rows":[{"id":1,"start_ts":10,"end_ts":5}],"more":false}`, nil),
		answer(VerbRun, nil, ipc.NewError(ipc.CodeRefused, "no").WithReason("not_configured")),
		answer(VerbJob, `{"job_id":1,"state":"running","rows":[]}`, nil))
	if _, err := l.Results(ctx, 0); !errors.Is(err, ErrBadAnswer) {
		t.Errorf("results: %v", err)
	}
	if _, _, err := l.Outages(ctx); !errors.Is(err, ErrBadAnswer) {
		t.Errorf("outages: %v", err)
	}
	var r *Refused
	if _, err := l.Run(ctx); !errors.As(err, &r) || r.Reason != "not_configured" {
		t.Errorf("run: %v", err)
	}
}

// A verb nmbd does not open to the bot is refused, and a missing nmbd is unreachable.
func TestNotOpenAndAbsent(t *testing.T) {
	l, ctx := start(t)
	var r *Refused
	if _, err := l.Run(ctx); !errors.As(err, &r) && !errors.Is(err, ErrUnreachable) {
		t.Errorf("unserved verb: %v", err)
	}
	l.Folder.Name = "missing"
	if _, err := l.Results(ctx, 0); !errors.Is(err, ErrUnreachable) {
		t.Errorf("absent: %v", err)
	}
}
