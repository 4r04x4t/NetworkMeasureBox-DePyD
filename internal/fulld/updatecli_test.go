//go:build !router

package fulld

import (
	"bytes"
	"context"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

func TestUpdateCLI(t *testing.T) {
	var calls []string
	avail := UpdateAnswer{State: "available", Available: true, Version: "1.2.0", Commit: "bbbb", Installed: "aaaa"}
	d := UpdateDeps{UID: 0, In: strings.NewReader("no\n"), Call: func(_ context.Context, verb string, out any) error {
		calls = append(calls, verb)
		a := out.(*UpdateAnswer)
		*a = avail
		if verb == VerbUpdateStage {
			a.State = "staged"
		}
		return nil
	}}
	var out, errb bytes.Buffer
	if Update(UpdateDeps{UID: 1000, Call: d.Call}, UpdateCheck, false, &out, &errb) != 1 || len(calls) != 0 {
		t.Fatal("not root")
	}
	if Update(d, UpdateCheck, false, &out, &errb) != 0 || strings.Join(calls, ",") != VerbUpdateCheck {
		t.Fatalf("check: %v %s", calls, errb.String())
	}
	calls = nil
	if Update(d, UpdateApply, false, &out, &errb) != 1 || strings.Join(calls, ",") != VerbUpdateCheck {
		t.Fatalf("apply answered no: %v", calls)
	}
	calls = nil
	d.In = strings.NewReader("yes\n")
	if Update(d, UpdateApply, false, &out, &errb) != 0 || strings.Join(calls, ",") != VerbUpdateCheck+","+VerbUpdateStage {
		t.Fatalf("apply yes: %v", calls)
	}
	calls = nil
	if Update(d, UpdateApply, true, &out, &errb) != 0 || len(calls) != 2 {
		t.Fatalf("apply --yes: %v", calls)
	}
	avail = UpdateAnswer{State: "failed", Error: "no release key"}
	calls = nil
	errb.Reset()
	if Update(d, UpdateApply, true, &out, &errb) != 1 || len(calls) != 1 || !strings.Contains(errb.String(), "no release key") {
		t.Fatalf("no key: %v %s", calls, errb.String())
	}
}

func TestInstalledBuild(t *testing.T) {
	in := installedBuild(func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: strings.Repeat("a", 40)},
			{Key: "vcs.time", Value: "2026-12-04T09:00:00Z"}}}, true
	})
	if in.Commit != strings.Repeat("a", 40) || !in.Time.Equal(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("%+v", in)
	}
	if in := installedBuild(func() (*debug.BuildInfo, bool) { return nil, false }); in.Commit != "" {
		t.Fatal("none")
	}
}
