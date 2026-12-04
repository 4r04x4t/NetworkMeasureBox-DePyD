//go:build !router

package sysact

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// TERMS: the two Ookla actions take no member; anything beside id and time is refused.
func TestOoklaWantClosedForm(t *testing.T) {
	for _, a := range []string{ActOoklaInstall, ActOoklaWithdraw} {
		if _, err := ParseWant(want(a, "", id1, 5)); err != nil {
			t.Errorf("%s refused: %v", a, err)
		}
		for _, bad := range []string{
			`{"action":"` + a + `","unit":"nmb-ookla.service","id":"` + id1 + `","at":5}`,
			`{"action":"` + a + `","lines":10,"id":"` + id1 + `","at":5}`,
			`{"action":"` + a + `","url":"https://x","id":"` + id1 + `","at":5}`,
		} {
			if _, err := ParseWant([]byte(bad)); err == nil {
				t.Errorf("accepted %s", bad)
			}
		}
	}
}

func TestOoklaActionsRun(t *testing.T) {
	a, fs, st := applier(1000)
	a.Run(want(ActOoklaInstall, "", id1, 1000))
	a.Run(want(ActOoklaWithdraw, "", id2, 1000))
	if !slices.Equal(fs.calls, []string{"ookla install", "ookla withdraw"}) || st.saved[0].Outcome != OutOK {
		t.Fatalf("%v %+v", fs.calls, st.saved)
	}
	a, fs, _ = applier(1000)
	if r, _ := a.Run(want(ActOoklaInstall, "", id1, 1000-MaxAgeS-1)); r.Outcome != OutStale || len(fs.calls) != 0 {
		t.Fatalf("a stale install ran: %+v %v", r, fs.calls)
	}
}

type execRec struct {
	calls []string
	fail  string
}

func (e *execRec) run(_ time.Duration, prog string, args ...string) ([]byte, int, error) {
	c := prog + " " + strings.Join(args, " ")
	e.calls = append(e.calls, c)
	if e.fail != "" && strings.Contains(c, e.fail) {
		return nil, 1, errors.New("failed")
	}
	return nil, 0, nil
}

// TERMS: the helper runs only the fixed install: the install unit, then the service; a failed
// install unit enables nothing.
func TestOoklaMachineFixedCommands(t *testing.T) {
	e := &execRec{}
	m := Machine{Exec: e.run}
	if err := m.OoklaInstall(); err != nil {
		t.Fatal(err)
	}
	if err := m.OoklaWithdraw(); err != nil {
		t.Fatal(err)
	}
	wantCalls := []string{
		"/usr/bin/systemctl start -- nmb-ookla-install.service",
		"/usr/bin/systemctl enable --now -- nmb-ookla.service",
		"/usr/bin/systemctl disable --now -- nmb-ookla.service",
		"/usr/bin/systemctl start -- nmb-ookla-withdraw.service",
	}
	if !slices.Equal(e.calls, wantCalls) {
		t.Fatalf("%q", e.calls)
	}
	e = &execRec{fail: OoklaInstallUnit}
	if err := (Machine{Exec: e.run}).OoklaInstall(); err == nil || len(e.calls) != 1 {
		t.Fatalf("a failed install went on: %v %q", err, e.calls)
	}
}
