//go:build !router

package runner

import (
	"errors"
	"strings"
	"testing"

	"nmb/internal/ipc"
)

// verbNames are the verbs Verbs serves on the general build (S-11h: speed.run_engine).
var verbNames = []string{VerbRun, VerbJob, VerbStop, VerbRunEngine}

// S-11h: speed.run_engine refuses an engine outside the set with its reason and a word over the
// bound as invalid, and starts a run of the automated engine for "".
func TestRunEngineVerb(t *testing.T) {
	f := newFixture(t)
	verbs := f.r.Verbs(ipc.Callers{Components: []string{"priv"}})
	h := verbs[3].Handle
	_, err := call(t, h, `{"engine":"nope"}`)
	var e *ipc.Error
	if !errors.As(err, &e) || e.Reason() != RefusedEngineMissing {
		t.Fatalf("unknown engine: %v", err)
	}
	if _, err := call(t, h, `{"engine":"`+strings.Repeat("a", maxEngineBytes+1)+`"}`); !errors.As(err, &e) || e.Code != ipc.CodeInvalid {
		t.Fatalf("long engine: %v", err)
	}
	if _, err := call(t, h, `{"engine":"x","other":1}`); err == nil {
		t.Fatal("an unknown member was taken")
	}
	res, err := call(t, h, `{}`)
	if err != nil || res.(RunAnswer).JobID < 1 {
		t.Fatalf("run: %v %v", res, err)
	}
	f.waitJob(res.(RunAnswer).JobID)
}
