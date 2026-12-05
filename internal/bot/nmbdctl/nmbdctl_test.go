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
	"nmb/internal/statefile"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"

	tclock "nmb/internal/testbed/clock"
)

func TestMain(m *testing.M) { host.Main(m) }

const hangLimit = 30 * time.Second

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
	checkReadCalls(t, ctx, l)
	st, err := l.Run(ctx, "")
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

// checkReadCalls: results and outages are read with values out of range or of a bad form left
// out.
func checkReadCalls(t *testing.T, ctx context.Context, l Link) {
	t.Helper()
	rows, err := l.Results(ctx, 0)
	if err != nil || len(rows) != 2 || *rows[0].DownBps != 7 || rows[0].UpBps != nil || rows[0].LossPct != nil || rows[1].Status != "" {
		t.Fatalf("results %+v %v", rows, err)
	}
	out, open, err := l.Outages(ctx)
	if err != nil || len(out) != 1 || open == nil || open.Cause != "" || out[0].Cause != "all_targets_lost" {
		t.Fatalf("outages %+v %+v %v", out, open, err)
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
	if _, err := l.Run(ctx, ""); !errors.As(err, &r) || r.Reason != "not_configured" {
		t.Errorf("run: %v", err)
	}
}

// A verb nmbd does not open to the bot is refused, and a missing nmbd is unreachable.
func TestNotOpenAndAbsent(t *testing.T) {
	l, ctx := start(t)
	var r *Refused
	if _, err := l.Run(ctx, ""); !errors.As(err, &r) && !errors.Is(err, ErrUnreachable) {
		t.Errorf("unserved verb: %v", err)
	}
	l.Folder.Name = "missing"
	if _, err := l.Results(ctx, 0); !errors.Is(err, ErrUnreachable) {
		t.Errorf("absent: %v", err)
	}
}

// S-11h: /ping reads the probe members of the record strictly: a member not of its form, a
// zone, lost above sent or a count out of range is left out; no member, no row.
func TestParsePing(t *testing.T) {
	rows, ok := ParsePing([]byte(`{"probe_targets":4,` +
		`"probe_1":"192.0.2.1 sent 120 lost 2 rtt_us 900/12345/30000/20000 jitter_us 40",` +
		`"probe_2":"2001:db8::1 sent 3 lost 3",` +
		`"probe_3":"2001:db8::2%eth0 sent 3 lost 0",` +
		`"probe_4":"192.0.2.9 sent 3 lost 4"}`))
	if !ok || len(rows) != 2 || *rows[0].AvgUs != 12345 || rows[0].Lost != 2 || rows[1].AvgUs != nil || rows[1].Addr.String() != "2001:db8::1" {
		t.Fatalf("%+v %v", rows, ok)
	}
	for _, d := range []string{`{"probe_targets":99,"probe_1":"192.0.2.1 sent 1 lost 0"}`, `{}`, `{"probe_targets":1,"probe_1":5}`,
		`{"probe_targets":1,"probe_1":"192.0.2.1 sent 1 lost 0 rtt_us 1/2/3"}`} {
		if rows, ok := ParsePing([]byte(d)); !ok || len(rows) != 0 {
			t.Errorf("%s: %+v %v", d, rows, ok)
		}
	}
	if _, ok := ParsePing([]byte(`[`)); ok {
		t.Error("not a record taken")
	}
}
