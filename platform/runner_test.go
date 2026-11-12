package platform_test

import (
	"strings"
	"testing"

	"nmb/internal/testbed/conformance"
	"nmb/internal/testbed/host"
	"nmb/platform"
)

func TestMain(m *testing.M) { host.Main(m) }

// contractShape is the exported API of this part of nmb/platform as F-04d 4.0.5, 4.0.6 and 4.16
// at 11f8cd9 give it, with the settlements of O-F04-383 (StartOpts field types) and O-F04-384
// (FailOnExit). A change here is a contract change (O-F04-454).
func contractShape() []string {
	return []string{
		"func (*Error) Error() string",
		"type Error struct{Op string; Object string; Code string; Errno string; Reason string; Needs string}",
		"type Process struct{Pidfd int; Pid int}",
		"type RunOpts struct{Stdin []byte; MaxOutput int; Env []string; FailOnExit bool}",
		"type RunResult struct{ExitCode int; Stdout []byte; Stderr []byte; Truncated bool; Duration time.Duration}",
		"type Runner interface{Run(context.Context, ToolID, []string, RunOpts) (RunResult, error); " +
			"Start(context.Context, ToolID, []string, StartOpts) (Process, error)}",
		"type StartOpts struct{User string; Group string; Caps []string; Stdout io.Writer; Stderr io.Writer; " +
			"ExtraFiles []*os.File; Env []string}",
		"type ToolID string",
	}
}

// O-F04-454: the types-only part keeps the contract's shape; drift fails here, not in a fake.
func TestAPIShape(t *testing.T) {
	got, err := conformance.APIShape(".")
	if err != nil {
		t.Fatal(err)
	}
	if want := contractShape(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("the exported API drifted from F-04d 4.16:\n got:\n  %s\nwant:\n  %s",
			strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// The error names its code and facts; an empty reason or errno is left out.
func TestErrorText(t *testing.T) {
	e := &platform.Error{Op: "run", Object: "nft", Code: "unsupported", Needs: "nft"}
	if got := e.Error(); got != "run nft: unsupported (needs nft)" {
		t.Fatalf("got %q", got)
	}
	e = &platform.Error{Op: "start", Object: "dnsmasq", Code: "permission", Errno: "EACCES", Reason: "folder writable"}
	if got := e.Error(); got != "start dnsmasq: permission (EACCES): folder writable" {
		t.Fatalf("got %q", got)
	}
}
