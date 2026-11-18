package status

import (
	"context"
	"encoding/json"
	"maps"
	"strings"
	"testing"
	"time"

	"nmb/internal/ipc"
	"nmb/internal/statefile"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/tier"
)

// T-IPC-3 (F-04c section 6): a reader shows unknown when the owner does not answer within 2 s
// (fake clock), never the last value.
func TestNoAnswerIsUnknown(t *testing.T) {
	clk := newClock()
	entered := make(chan struct{}, 1)
	hung := ipc.Verb{Spec: getSpec(), Handle: func(ctx context.Context, _ *ipc.Request) (any, error) {
		entered <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	dir := runDir(t)
	srv, err := ipc.NewServer(ipc.Config{Clock: clk, Self: []string{"netd"}, Peers: everyone{}, Verbs: []ipc.Verb{hung}})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := ipc.Listen(dir, ipc.SocketName, statefile.AnyGroup)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})
	cl := served{clk: clk, dir: dir}.dial(t)
	done := make(chan View, 1)
	ctx := tier.RealDeadline(t, 30*time.Second)
	go func() { done <- Get(ctx, clk, cl, "netd") }()
	<-entered
	if err := clk.BlockUntilPending(2, 0); err != nil {
		t.Fatal(err)
	}
	clk.Advance(3 * time.Second)
	if v := <-done; v.Known || v.Reason != ReasonNoAnswer {
		t.Fatalf("no answer: %+v", v)
	}
}

// Decode takes a record from another process strictly: every refusal is an error, so the reader
// shows unknown.
func TestDecodeRefuses(t *testing.T) {
	clk := newClock()
	b, err := publisher(t, clk, 1).Record()
	if err != nil {
		t.Fatal(err)
	}
	good := string(b)
	if _, err := Decode(b); err != nil {
		t.Fatalf("the publisher's record: %v", err)
	}
	for what, bad := range map[string]string{
		"unknown member":   strings.Replace(good, `"format"`, `"extra":1,"format"`, 1),
		"duplicate member": strings.Replace(good, `"format":"nmb-status/1"`, `"format":"nmb-status/1","format":"nmb-status/1"`, 1),
		"wrong format":     strings.Replace(good, `nmb-status/1`, `nmb-status/2`, 1),
		"missing errors":   strings.Replace(good, `"errors":[],`, ``, 1),
		"null errors":      strings.Replace(good, `"errors":[]`, `"errors":null`, 1),
		"seq 0":            strings.Replace(good, `"seq":1`, `"seq":0`, 1),
		"bad boot":         strings.Replace(good, `"boot":"`, `"boot":"x`, 1),
		"bad state":        strings.Replace(good, `"state":"starting"`, `"state":"fine"`, 1),
		"bad level":        strings.Replace(good, `"level":"info"`, `"level":"loud"`, 1),
		"small max_age":    strings.Replace(good, `"max_age_ms":10000`, `"max_age_ms":10`, 1),
		"details a list":   strings.Replace(good, `"details":{}`, `"details":[]`, 1),
		"not JSON":         good[:len(good)-1],
		"too large":        good[:len(good)-1] + `,"x":"` + strings.Repeat("a", MaxRecordBytes) + `"}`,
	} {
		if bad == good && what != "not JSON" {
			t.Fatalf("%s: the replacement did not apply to %s", what, good)
		}
		if _, err := Decode([]byte(bad)); err == nil {
			t.Errorf("%s accepted", what)
		}
	}
}

// A slow subscriber loses records, counted, and never blocks Publish (F-04c 3.10.3).
func TestSlowSubscriberDropsCounted(t *testing.T) {
	clk := newClock()
	p := publisher(t, clk, 1)
	sub := p.Subscribe(2)
	defer sub.Close()
	for i := 0; i < 5; i++ {
		if err := p.Publish(Update{State: StateOK}); err != nil {
			t.Fatal(err)
		}
	}
	if sub.Dropped() != 3 || len(sub.C()) != 2 {
		t.Fatalf("dropped %d, kept %d", sub.Dropped(), len(sub.C()))
	}
	sub.Close()
	if _, open := <-drain(sub); open {
		t.Fatal("a closed subscription still delivers")
	}
}

func drain(s *Subscription) <-chan []byte {
	for len(s.C()) > 0 {
		<-s.C()
	}
	return s.C()
}

// FuzzStatusDecode (a record from another process is untrusted input): Decode never panics, and
// whatever it accepts passes its own check again after encoding and can be judged.
func FuzzStatusDecode(f *testing.F) {
	p, err := NewPublisher(Options{Clock: newClock(), Component: "netd", MaxAge: maxAge,
		LastRestart: Restart{Reason: "first_start", TS: 1}, Level: info})
	if err != nil {
		f.Fatal(err)
	}
	b, _ := p.Record()
	f.Add(b)
	f.Add([]byte(`{"format":"nmb-status/1"}`))
	f.Add([]byte(`{}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		rec, err := Decode(raw)
		if err != nil {
			return
		}
		again, err := ipc.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Decode(again); err != nil {
			t.Fatalf("an accepted record does not decode after encoding: %v", err)
		}
		_ = Judge(rec, clockStamp(newClock()), true)
	})
}

// T-IPC-3 and T-C03-82 over IPC (review round 1): Get, the reader every later package uses,
// judges the record it receives with its own clock: fresh after a Publish, unknown (stale) when
// the owner's main loop stopped touching for more than max_age_ms while its status.get still
// answers, and unknown (other_boot) for the record of another boot.
func TestGetJudgesFreshness(t *testing.T) {
	clk := newClock()
	p := publisher(t, clk, 1)
	if err := p.Publish(Update{State: StateOK}); err != nil {
		t.Fatal(err)
	}
	sb := serve(t, clk, p)
	ctx := tier.RealDeadline(t, 30*time.Second)
	if v := Get(ctx, clk, sb.dial(t), "netd"); !v.Known || v.Record.State != StateOK {
		t.Fatalf("fresh: %+v", v)
	}
	clk.Advance(maxAge + time.Millisecond) // the loop hung: no Touch; status.get still answers
	if v := Get(ctx, clk, sb.dial(t), "netd"); v.Known || v.Reason != ReasonStale || v.Record.State != StateOK {
		t.Fatalf("a hung owner's old record over IPC: %+v", v)
	}
	p.Touch()
	if v := Get(ctx, clk, sb.dial(t), "netd"); !v.Known {
		t.Fatalf("touched again: %+v", v)
	}
	other := fake.New(time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC), nil)
	other.NewBoot(time.Minute)
	if v := Get(ctx, other, sb.dial(t), "netd"); v.Known || v.Reason != ReasonOtherBoot {
		t.Fatalf("a reader of another boot: %+v", v)
	}
	if v := Get(ctx, clk, sb.dial(t), "wifi"); v.Known || v.Reason != ReasonInvalid {
		t.Fatalf("netd's record on the socket asked for wifi (review round 2): %+v", v)
	}
}

// F-04c 3.10.4 (review round 2, security minor): a build that does not know its version leaves
// the member out (never "" or a placeholder), and readers take such a record.
func TestUnknownVersionLeftOut(t *testing.T) {
	clk := newClock()
	p, err := NewPublisher(Options{Clock: clk, Component: "netd", MaxAge: maxAge, Version: "",
		LastRestart: Restart{Reason: "first_start", TS: 1}, Level: info})
	if err != nil {
		t.Fatal(err)
	}
	b, err := p.Record()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"version"`) {
		t.Fatalf("a record without a known version names one: %s", b)
	}
	if v := read(t, p, clk); !v.Known || v.Record.Version != "" {
		t.Fatalf("a record without a version: %+v", v)
	}
}

// The reader's rule at its edge (review round 1): an age of exactly max_age_ms is fresh, one
// millisecond more is stale.
func TestJudgeBoundary(t *testing.T) {
	clk := newClock()
	p := publisher(t, clk, 1)
	clk.Advance(maxAge)
	if v := read(t, p, clk); !v.Known {
		t.Fatalf("exactly max_age_ms: %+v", v)
	}
	clk.Advance(time.Millisecond)
	if v := read(t, p, clk); v.Known || v.Reason != ReasonStale {
		t.Fatalf("max_age_ms + 1 ms: %+v", v)
	}
}

// Decode's member rules (review round 1): every member F-04c 3.10.4 always writes is required (a
// missing integer would read as 0); no member is null; version is left out or a version text,
// never ""; members by their exact names (encoding/json alone reads seq 77 and state failed from
// the case variants).
func TestDecodeMembers(t *testing.T) {
	b, err := publisher(t, newClock(), 1).Record()
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"format", "component", "state", "seq", "as_of_ts", "as_of_mono", "boot",
		"max_age_ms", "level", "last_restart", "errors", "details"} {
		without := maps.Clone(m)
		delete(without, k)
		if _, err := Decode(encode(t, without)); err == nil {
			t.Errorf("a record without %s accepted", k)
		}
	}
	for k, v := range map[string]string{"as_of_ts": "null", "version": "null", "level_until_ts": "null", "details_cut": "null"} {
		with := maps.Clone(m)
		with[k] = json.RawMessage(v)
		if _, err := Decode(encode(t, with)); err == nil {
			t.Errorf("a record with %s %s accepted", k, v)
		}
	}
	good := string(b)
	for what, bad := range map[string]string{
		"empty version":     strings.Replace(good, `"version":"dev+0123456789ab"`, `"version":""`, 1),
		"Seq after seq":     strings.Replace(good, `"seq":1`, `"seq":1,"Seq":77`, 1),
		"STATE after state": strings.Replace(good, `"state":"starting"`, `"state":"starting","STATE":"failed"`, 1),
		"SEQ only":          strings.Replace(good, `"seq":1`, `"SEQ":1`, 1),
	} {
		if bad == good {
			t.Fatalf("%s: the replacement did not apply", what)
		}
		if rec, err := Decode([]byte(bad)); err == nil {
			t.Errorf("%s accepted: seq %d state %s", what, rec.Seq, rec.State)
		}
	}
}

func encode(t *testing.T, m map[string]json.RawMessage) []byte {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
