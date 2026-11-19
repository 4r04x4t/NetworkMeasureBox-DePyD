package redact_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"nmb/internal/redact"
	"nmb/internal/redact/redacttest"
	"nmb/internal/testbed/fakeexec"
	"nmb/internal/testbed/fakesys"
	"nmb/internal/testbed/host"
	"nmb/platform"
)

func TestMain(m *testing.M) { host.Main(m) }

// c03Scrubber is C-03's hook interface (C-03@cde5573 3.1.6, O-F04-295), written out here until
// C-03's interface package is on main.
type c03Scrubber interface {
	Scrub(dst, src []byte) []byte
	RefusedName(name string) bool
}

// argvGuard is the method of B-6's runner interface (5.7).
type argvGuard interface {
	CheckArgv(tool platform.ToolID, argv []string) error
}

var (
	_ c03Scrubber = (*redact.Scrubber)(nil)
	_ c03Scrubber = (*redact.Live)(nil)
	_ argvGuard   = (*redact.Scrubber)(nil)
	_ argvGuard   = (*redact.Live)(nil)
)

// T-43: the withheld state before the first build and after a failed rebuild (the old scrubber
// is never kept), one event per entry, ready again after a good build; RefusedName in every
// state.
func TestLiveWithheldState(t *testing.T) {
	sec := host.Secrets(t)
	var events []string
	l := redact.NewLive(redact.ProfileLog, func(reason string) { events = append(events, reason) })
	old, fresh := sec.New(), sec.New()
	checkWithheld(t, l, old)
	if !l.RefusedName("wifi_password") || l.RefusedName("user_agent") || l.RefusedName("share_wifi_password") {
		t.Errorf("RefusedName wrong while withheld")
	}
	if err := l.Rebuild(redact.Needles{{Key: "a", Value: old, Kind: redact.KindSecret}}); err != nil || !l.Ready() {
		t.Fatalf("first build: %v", err)
	}
	if out := l.Scrub(nil, []byte("x "+old)); string(out) != "x [REDACTED_SECRET]" {
		t.Errorf("after the build: %q", out)
	}
	if err := l.Rebuild(overLimit(fresh)); err == nil {
		t.Fatal("a needle set over the limits was built")
	}
	checkWithheld(t, l, fresh)
	_ = l.Rebuild(overLimit(fresh))
	if len(events) != 1 || events[0] != redact.FaultTooManyNeedles {
		t.Errorf("events %v, want one too_many_needles", events)
	}
	if err := l.Rebuild(redact.Needles{{Key: "b", Value: fresh, Kind: redact.KindSecret}}); err != nil || !l.Ready() {
		t.Fatalf("rebuild: %v", err)
	}
	redacttest.NoLeak(t, l.Scrub(nil, []byte(fresh)), redact.Needles{{Key: "b", Value: fresh}}, redacttest.MinPart)
}

func checkWithheld(t *testing.T, l *redact.Live, secret string) {
	t.Helper()
	if l.Ready() || l.Scrubber() != nil {
		t.Errorf("Ready while withheld")
	}
	if out := l.Scrub(nil, []byte("line with "+secret)); string(out) != redact.WithheldText {
		t.Errorf("withheld Scrub gave %q", out)
	}
	if out := l.Scrub(nil, nil); len(out) != 0 {
		t.Errorf("an empty input gave %q", out)
	}
	var e *redact.Error
	if err := l.CheckArgv("ping", []string{"-c", "1"}); !errors.As(err, &e) || e.Reason != redact.ReasonScrubberNotReady {
		t.Errorf("CheckArgv while withheld: %v", err)
	}
}

func overLimit(secret string) redact.Needles {
	n := redact.Needles{{Key: "new", Value: secret, Kind: redact.KindSecret}}
	for i := 0; len(n) <= redact.MaxNeedles; i++ {
		n = append(n, redact.Needle{Key: "k", Value: "value-" + strconv.Itoa(i), Kind: redact.KindSecret})
	}
	return n
}

// T-44: the runner's masker (F-06a's fakeexec.WithMasker) built with redact.Masker from a
// *Scrubber and from a *Live: planted values in a failing tool's stderr do not reach
// tool_failed; a withheld Live gives the withheld text.
func TestRunnerMasker(t *testing.T) {
	sec := host.Secrets(t)
	n := redact.Needles{{Key: "s", Value: sec.New(), Kind: redact.KindSecret},
		{Key: "holder", Value: wgKey(sec), Kind: redact.KindSecret},
		{Key: "network.pppoe_username", Value: "dslq7xzk9w", Kind: redact.KindPersonal}}
	stderr := "error: auth " + n[0].Value + " key " + n[1].Value + " user dslq7xzk9w"
	live := redact.NewLive(redact.ProfileLog, nil)
	if err := live.Rebuild(n); err != nil {
		t.Fatal(err)
	}
	for name, m := range map[string]redact.Scrubbing{"scrubber": build(t, redact.ProfileLog, n), "live": live} {
		err := failingRun(t, redact.Masker(m), stderr)
		redacttest.NoLeak(t, []byte(err.Error()), n, redacttest.MinPart)
		if !strings.Contains(err.Error(), "[REDACTED_SECRET]") {
			t.Errorf("%s: stderr not in tool_failed: %v", name, err)
		}
	}
	err := failingRun(t, redact.Masker(redact.NewLive(redact.ProfileLog, nil)), stderr)
	if !strings.Contains(err.Error(), redact.WithheldText) {
		t.Errorf("withheld masker: %v", err)
	}
}

func failingRun(t *testing.T, m func([]byte) []byte, stderr string) error {
	t.Helper()
	p, err := fakesys.ByName("debian-13")
	if err != nil {
		t.Fatal(err)
	}
	a := fakeexec.Response{Source: "made up: a failing tool", Tool: "ip", Args: []string{"link"}, Exit: 1, Stderr: stderr}
	r := fakeexec.New(t, p, []fakeexec.Response{a}, fakeexec.WithMasker(m))
	_, err = r.Run(context.Background(), "ip", []string{"link"}, platform.RunOpts{FailOnExit: true})
	if err == nil {
		t.Fatal("the failing tool did not fail")
	}
	return err
}
