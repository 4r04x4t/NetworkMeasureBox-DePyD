package scenario

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeNetd is nmb-netd: a timed change, its revert, and the network as the test sets it.
type fakeNetd struct {
	mu        sync.Mutex
	look      Look
	saved     Look
	sets      []time.Duration
	reverts   int
	setErr    error
	revertErr error
	onLook    func(*Look) // the network moving (a cable, a device)
}

func (f *fakeNetd) Look(context.Context) (Look, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.onLook != nil {
		f.onLook(&f.look)
	}
	return f.look, nil
}

func (f *fakeNetd) Set(_ context.Context, id string, v map[string]string, d time.Duration) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.setErr != nil {
		return "", f.setErr
	}
	if f.look.Pending != "" {
		return "confirm_pending", nil
	}
	f.sets, f.saved = append(f.sets, d), f.look
	f.look.Pending = id
	if m := v["mode"]; m == "router" {
		f.look.Mode = m
	} else if m != "" {
		f.look.Choice = m
	}
	return "", nil
}

func (f *fakeNetd) Revert(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.revertErr != nil {
		return f.revertErr
	}
	if f.look.Pending != id {
		return errors.New("unknown_change")
	}
	f.reverts++
	f.look = f.saved
	return nil
}

func (f *fakeNetd) Harmless(context.Context) (map[string]string, error) {
	return map[string]string{"dhcp_lease_time": ""}, nil
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *fakeClock) Sleep(_ context.Context, d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
	time.Sleep(time.Millisecond)
}

func bed(f *fakeNetd) *Runner {
	c := &fakeClock{now: time.Unix(1_800_000_000, 0)}
	n := 0
	return &Runner{Env: f, Now: c.Now, Sleep: c.Sleep, PersonLimit: 2 * time.Second,
		NewID: func() (string, error) { n++; return strings.Repeat("a", n), nil }}
}

// answerAll answers every waiting step with a until the run ends.
func answerAll(t *testing.T, r *Runner, a string) {
	t.Helper()
	go func() {
		for i := 0; i < 2000; i++ {
			if st := r.Status(); st.Phase == PhaseDone {
				return
			} else if st.Phase == PhaseWaiting {
				_ = r.Answer(a)
			}
			time.Sleep(time.Millisecond)
		}
	}()
	r.Wait()
}

func verdicts(st State) map[string]string {
	m := map[string]string{}
	for _, x := range st.Results {
		m[x.Step+"/"+x.Check] = x.Verdict
	}
	return m
}

func TestRouterScenarioPassesAndRestores(t *testing.T) {
	f := &fakeNetd{look: Look{Mode: "standalone", Choice: "standalone", Online: true, WiFiKey: true}}
	f.onLook = func(l *Look) {
		if l.Mode == "router" && l.Pending != "" {
			l.Clients = 1
		}
	}
	r := bed(f)
	st, err := r.Start(context.Background(), "router")
	if err != nil || st.Phase != PhaseRunning || !strings.HasPrefix(st.ChangeID, Prefix) {
		t.Fatalf("%+v %v", st, err)
	}
	if _, err := r.Start(context.Background(), "router"); !errors.Is(err, ErrBusy) {
		t.Fatalf("second start: %v", err)
	}
	answerAll(t, r, AnswerDone)
	st = r.Status()
	v := verdicts(st)
	if len(f.sets) != 1 || f.sets[0] != Watchdog || f.reverts != 1 || f.look.Mode != "standalone" || f.look.Pending != "" {
		t.Fatalf("netd: sets %v reverts %d look %+v", f.sets, f.reverts, f.look)
	}
	if v["router-up/router mode with internet"] != Pass || v["wifi-client/a device got an address from the box"] != Pass ||
		v["web-ui/person's verdict"] != Pass || v["restore/back in standalone mode"] != Pass || st.Phase != PhaseDone {
		t.Fatalf("%+v", st.Results)
	}
	// wan-loss: the fake stays online, so the person's cable pull is not seen: recorded as fail
	if v["wan-loss/WAN lost"] != Fail {
		t.Fatalf("wan-loss %+v", v)
	}
}

func TestPreflightFailChangesNothing(t *testing.T) {
	f := &fakeNetd{look: Look{Mode: "router", Online: true}}
	r := bed(f)
	st, err := r.Start(context.Background(), "pppoe")
	if err != nil || st.Phase != PhaseDone || len(f.sets) != 0 {
		t.Fatalf("%+v %v sets %v", st, err, f.sets)
	}
	if _, err := r.Start(context.Background(), "nope"); !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
}

func TestAbortAndNoAnswerStillRestore(t *testing.T) {
	f := &fakeNetd{look: Look{Mode: "standalone", Online: true}}
	r := bed(f)
	if _, err := r.Start(context.Background(), "auto"); err != nil {
		t.Fatal(err)
	}
	for r.Status().Phase != PhaseWaiting {
		time.Sleep(time.Millisecond)
	}
	if err := r.Answer("maybe"); !errors.Is(err, ErrAnswer) {
		t.Fatal(err)
	}
	if err := r.Abort(); err != nil {
		t.Fatal(err)
	}
	r.Wait()
	if f.reverts != 1 || f.look.Pending != "" {
		t.Fatalf("not restored: %d %+v", f.reverts, f.look)
	}
	if err := r.Abort(); !errors.Is(err, ErrNotRunning) {
		t.Fatal(err)
	}
	if err := r.Answer(AnswerDone); !errors.Is(err, ErrNotWaiting) {
		t.Fatal(err)
	}
}

func TestRevertFailureLeavesNetdWatchdog(t *testing.T) {
	f := &fakeNetd{look: Look{Mode: "standalone", Online: true}, revertErr: errors.New("netd down")}
	r := bed(f)
	_, _ = r.Start(context.Background(), "auto")
	answerAll(t, r, AnswerSkip)
	v := verdicts(r.Status())
	if v["restore/change reverted"] != Fail || f.look.Pending == "" {
		t.Fatalf("%+v", r.Status().Results)
	}
}

func TestArmRefusedRunsNoStep(t *testing.T) {
	f := &fakeNetd{look: Look{Mode: "standalone", Online: true}, setErr: errors.New("netd down")}
	r := bed(f)
	_, _ = r.Start(context.Background(), "auto")
	r.Wait()
	for _, x := range r.Status().Results {
		if x.Step == "auto-on" {
			t.Fatalf("a step ran without the watchdog: %+v", x)
		}
	}
}

func TestWatchdogTestAndRecover(t *testing.T) {
	f := &fakeNetd{look: Look{Mode: "standalone"}}
	r := bed(f)
	for _, x := range r.WatchdogTest(context.Background()) {
		if x.Verdict != Pass {
			t.Fatalf("%+v", x)
		}
	}
	if f.reverts != 1 || f.look.Pending != "" {
		t.Fatalf("%+v", f.look)
	}
	f.look.Pending, f.saved = Prefix+"old", f.look
	r.Recover(context.Background())
	if f.look.Pending != "" {
		t.Fatal("left change not reverted")
	}
	f.look.Pending = "owner-change"
	f.saved = Look{Mode: "x"}
	r.Recover(context.Background())
	if f.look.Pending != "owner-change" {
		t.Fatal("an owner's change was reverted")
	}
}

func TestPlanIsDry(t *testing.T) {
	f := &fakeNetd{look: Look{Mode: "standalone", Online: true, WiFiKey: true}}
	r := bed(f)
	for _, s := range All() {
		sc, pre, err := r.Plan(context.Background(), s.ID)
		if err != nil || len(sc.Steps) == 0 || len(pre) == 0 || len(sc.Change) == 0 {
			t.Fatalf("%s: %v", s.ID, err)
		}
		for _, st := range sc.Steps {
			if st.Key == "" || st.Say == "" || (!st.Person && st.Until == nil) {
				t.Errorf("%s/%s incomplete", s.ID, st.ID)
			}
		}
	}
	if len(f.sets) != 0 {
		t.Fatal("dry run changed the network")
	}
}
