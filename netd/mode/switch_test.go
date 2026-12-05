package mode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	nmbclock "nmb/internal/clock"
	tbclock "nmb/internal/testbed/clock"
	"nmb/netd/link"
)

type fakeApplier struct {
	kernel   string
	fail     map[string]bool
	rollFail bool
	calls    []string
}

func (f *fakeApplier) Checkpoint(context.Context) (any, error) { return f.kernel, nil }
func (f *fakeApplier) Apply(_ context.Context, m string) error {
	f.calls = append(f.calls, "apply:"+m)
	if f.fail[m] {
		f.kernel = "half-" + m
		return errors.New("step failed")
	}
	f.kernel = m
	return nil
}
func (f *fakeApplier) Rollback(_ context.Context, saved any) error {
	f.calls = append(f.calls, "rollback")
	if f.rollFail {
		return errors.New("rollback failed")
	}
	f.kernel = saved.(string)
	return nil
}

type memStore struct {
	p   *Pending
	err error
}

func (m *memStore) Load() (*Pending, error) { return m.p, m.err }
func (m *memStore) Save(p Pending) error    { m.p = &p; return nil }
func (m *memStore) Clear() error            { m.p = nil; return nil }

func setup(t *testing.T) (*Switcher, *fakeApplier, *memStore, func(time.Duration) nmbclock.Mono) {
	t.Helper()
	c := tbclock.New(time.Unix(1700000000, 0), time.UTC)
	base := c.Mono()
	at := func(d time.Duration) nmbclock.Mono { return base.Add(d) }
	f := &fakeApplier{kernel: link.ModeStandalone, fail: map[string]bool{}}
	st := &memStore{}
	s := &Switcher{Applier: f, Store: st, Boot: "b1", Wall: func() int64 { return 1000 }}
	s.Start(context.Background(), link.ModeStandalone)
	return s, f, st, at
}

func TestAutoNeverEntersRouterOrBridge(t *testing.T) {
	s, f, _, at := setup(t)
	ctx := context.Background()
	for _, m := range []string{link.ModeRouter, link.ModeBridge} {
		if code := s.Auto(ctx, link.Candidate{Mode: m, Ready: true}); code != CodeAutoRefused {
			t.Fatalf("auto %s: code %q", m, code)
		}
	}
	if s.Active() != link.ModeStandalone || len(f.calls) != 0 {
		t.Fatalf("active %s calls %v", s.Active(), f.calls)
	}
	_ = at
}

func TestTimedConfirmKeeps(t *testing.T) {
	s, f, st, at := setup(t)
	ctx := context.Background()
	r := s.Request(ctx, Request{Mode: link.ModeRouter, Channel: "cli", ChangeID: "c1"}, at(0))
	if !r.Applied || r.ConfirmBy != 1300 || st.p == nil || f.kernel != link.ModeRouter {
		t.Fatalf("request %+v store %+v kernel %s", r, st.p, f.kernel)
	}
	if s.Confirm("other") == nil {
		t.Fatal("wrong id confirmed")
	}
	if err := s.Confirm("c1"); err != nil || st.p != nil {
		t.Fatalf("confirm %v store %+v", err, st.p)
	}
	s.Tick(ctx, at(time.Hour))
	if s.Active() != link.ModeRouter {
		t.Fatalf("confirmed change reverted: %s", s.Active())
	}
}

func TestTimedConfirmRevertsOnTimeout(t *testing.T) {
	s, f, st, at := setup(t)
	ctx := context.Background()
	s.Request(ctx, Request{Mode: link.ModeRouter, ChangeID: "c1", Deadline: time.Minute}, at(0))
	s.Tick(ctx, at(59*time.Second))
	if s.Active() != link.ModeRouter {
		t.Fatal("reverted before the deadline")
	}
	s.Tick(ctx, at(60*time.Second))
	if s.Active() != link.ModeStandalone || f.kernel != link.ModeStandalone || st.p != nil {
		t.Fatalf("not reverted: %s %s %+v", s.Active(), f.kernel, st.p)
	}
	if l := s.Status(at(0)).Last; l.Reason != ReasonRevert || l.Result != "ok" {
		t.Fatalf("last %+v", l)
	}
}

func TestSecondChangeWhilePending(t *testing.T) {
	s, _, _, at := setup(t)
	ctx := context.Background()
	s.Request(ctx, Request{Mode: link.ModeRouter, ChangeID: "c1"}, at(0))
	if r := s.Request(ctx, Request{Mode: link.ModeBridge, ChangeID: "c2"}, at(0)); r.Code != CodePending {
		t.Fatalf("got %+v", r)
	}
	if c := s.Auto(ctx, link.Candidate{Mode: link.ModeStandalone, Ready: true}); c != "" || s.Active() != link.ModeRouter {
		t.Fatal("auto acted while a change was pending")
	}
}

func TestRequestValidation(t *testing.T) {
	s, f, _, at := setup(t)
	for _, r := range []Request{
		{Mode: "mode_x", ChangeID: "c"}, {Mode: link.ModeRouter}, {Mode: link.ModeRouter, ChangeID: "a/b"},
		{Mode: link.ModeRouter, ChangeID: "c", Deadline: 59 * time.Second},
		{Mode: link.ModeRouter, ChangeID: "c", Deadline: 901 * time.Second},
	} {
		if got := s.Request(context.Background(), r, at(0)); got.Code != CodeInvalid {
			t.Errorf("%+v: %+v", r, got)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("invalid request changed something: %v", f.calls)
	}
}

func TestFailedSwitchRollsBack(t *testing.T) {
	s, f, st, at := setup(t)
	f.fail[link.ModeRouter] = true
	r := s.Request(context.Background(), Request{Mode: link.ModeRouter, ChangeID: "c1"}, at(0))
	if r.Applied || r.Code != CodeApplyFailed || st.p != nil {
		t.Fatalf("result %+v pending %+v", r, st.p)
	}
	if f.kernel != link.ModeStandalone || s.Active() != link.ModeStandalone || s.Status(at(0)).State != StateOK {
		t.Fatalf("kernel %s active %s", f.kernel, s.Active())
	}
}

func TestRollbackFailsIsFailed(t *testing.T) {
	s, f, _, at := setup(t)
	f.fail[link.ModeRouter], f.rollFail = true, true
	r := s.Request(context.Background(), Request{Mode: link.ModeRouter, ChangeID: "c1"}, at(0))
	if r.Code != CodeApplyFailed && r.Code != CodeRollbackFailed {
		t.Fatalf("%+v", r)
	}
	if s.Status(at(0)).State != StateFailed {
		t.Fatalf("state %s", s.Status(at(0)).State)
	}
}

func TestRestartWhilePendingReverts(t *testing.T) {
	f := &fakeApplier{kernel: link.ModeRouter, fail: map[string]bool{}}
	st := &memStore{p: &Pending{Format: PendingFormat, ChangeID: "c1", Previous: link.ModeStandalone, Target: link.ModeRouter}}
	s := &Switcher{Applier: f, Store: st}
	s.Start(context.Background(), link.ModeRouter)
	if s.Active() != link.ModeStandalone || f.kernel != link.ModeStandalone || st.p != nil {
		t.Fatalf("active %s kernel %s", s.Active(), f.kernel)
	}
	st2 := &memStore{err: errors.New("garbage")}
	s2 := &Switcher{Applier: f, Store: st2}
	f.kernel = link.ModeBridge
	s2.Start(context.Background(), link.ModeBridge)
	if s2.Active() != link.ModeStandalone {
		t.Fatalf("unreadable record: %s", s2.Active())
	}
}

func TestSameModeNoRebuild(t *testing.T) {
	s, f, st, at := setup(t)
	if r := s.Request(context.Background(), Request{Mode: link.ModeStandalone, ChangeID: "c"}, at(0)); !r.Applied || st.p != nil || len(f.calls) != 0 {
		t.Fatalf("%+v %v", r, f.calls)
	}
}

func TestFileStore(t *testing.T) {
	dir := t.TempDir()
	fs := FileStore{Path: filepath.Join(dir, "pending.json")}
	if p, err := fs.Load(); p != nil || err != nil {
		t.Fatalf("empty: %v %v", p, err)
	}
	want := Pending{Format: PendingFormat, ChangeID: "c1", Kind: "mode", Previous: link.ModeStandalone, Target: link.ModeRouter, Boot: "b"}
	if err := fs.Save(want); err != nil {
		t.Fatal(err)
	}
	if p, err := fs.Load(); err != nil || *p != want {
		t.Fatalf("%+v %v", p, err)
	}
	for _, bad := range []string{`{"format":"x"}`, `{"format":"nmb-netd-pending/1","change_id":"c","previous":"standalone","target":"router","extra":1}`, `[`} {
		if err := os.WriteFile(fs.Path, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := fs.Load(); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if err := os.Remove(fs.Path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "x"), fs.Path); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Load(); err == nil {
		t.Error("followed a link")
	}
	if err := fs.Clear(); err != nil {
		t.Fatal(err)
	}
}

func FuzzParsePending(f *testing.F) {
	f.Add([]byte(`{"format":"nmb-netd-pending/1","change_id":"c","previous":"standalone","target":"router"}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		if p, err := parsePending(b); err == nil && (!Valid(p.Previous) || !ValidChangeID(p.ChangeID)) {
			t.Fatal("invalid record accepted")
		}
	})
}

// Enter: the setting's mode is applied without a confirm; refused while a person's change is
// pending and for an unknown mode.
func TestEnter(t *testing.T) {
	s, f, _, at := setup(t)
	ctx := context.Background()
	if c := s.Enter(ctx, "mode_x", ReasonSetting); c != CodeInvalid {
		t.Fatalf("unknown mode: %q", c)
	}
	if c := s.Enter(ctx, link.ModeRouter, ReasonAuto); c != "" || s.Active() != link.ModeRouter || f.kernel != link.ModeRouter {
		t.Fatalf("enter: %q %s", c, s.Active())
	}
	if st := s.Status(at(0)); st.Pending != nil || st.Last.Reason != ReasonAuto {
		t.Fatalf("status %+v", st)
	}
	s.Request(ctx, Request{Mode: link.ModeStandalone, ChangeID: "c1"}, at(0))
	if c := s.Enter(ctx, link.ModeRouter, ReasonAuto); c != CodePending || s.Active() != link.ModeStandalone {
		t.Fatalf("pending: %q %s", c, s.Active())
	}
}
