//go:build !router

package oonisvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/ooni"
	fake "nmb/internal/testbed/clock"
)

func TestParseRunRequest(t *testing.T) {
	for _, ok := range []string{`{"op":"run","groups":["websites"]}`, `{"op":"run","groups":["im","middlebox"],"upload":true}`,
		`{"op":"run","groups":["websites"],"url":"https://example.com"}`} {
		if _, err := ParseRequest([]byte(ok)); err != nil {
			t.Errorf("%s refused", ok)
		}
	}
	for _, bad := range []string{`{"op":"run"}`, `{"op":"run","groups":[]}`, `{"op":"run","groups":["performance"]}`,
		`{"op":"run","groups":["im","im"]}`, `{"op":"run","groups":["im"],"url":"https://example.com"}`,
		`{"op":"run","groups":["websites"],"url":"https://127.0.0.1/"}`, `{"op":"run","groups":["websites"],"url":"--help"}`,
		`{"op":"run","groups":["websites"],"url":"example.com"}`, // not in its clean form
		`{"op":"status","groups":["im"]}`, `{"op":"prepare","upload":true}`, `{"op":"remove","url":"https://example.com"}`} {
		if _, err := ParseRequest([]byte(bad)); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

// TestArgs: --yes always, -n unless the owner consented to uploading, the URL only as -i's value.
func TestArgs(t *testing.T) {
	a := Args("/h", "/r/x.jsonl", "web_connectivity", "", false)
	if a[0] != "--yes" || !slices.Contains(a, "-n") || !slices.Contains(a, "--max-runtime") || slices.Contains(a, "-i") {
		t.Fatalf("%q", a)
	}
	a = Args("/h", "/r/x.jsonl", "web_connectivity", "https://example.com/", true)
	if slices.Contains(a, "-n") || a[len(a)-2] != "-i" || a[len(a)-1] != "https://example.com/" {
		t.Fatalf("%q", a)
	}
	if a = Args("/h", "/o", "telegram", "", false); a[len(a)-1] != "telegram" || !slices.Contains(a, "-n") {
		t.Fatalf("%q", a)
	}
}

// installSelf puts this test binary as the pinned program (TestMain is its fake miniooni).
func installSelf(t *testing.T) *Program {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.Open(self) // #nosec G304 -- the test binary
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	dir := t.TempDir()
	dst, err := os.OpenFile(filepath.Join(dir, ooni.ProgramName), os.O_CREATE|os.O_WRONLY, 0o700) // #nosec G302 G304 -- the mode the code under test expects of a fixture
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(dst, h), src); err != nil {
		t.Fatal(err)
	}
	_ = dst.Close()
	return &Program{Dir: dir, Asset: ooni.Asset{Name: "m", SHA256: hex.EncodeToString(h.Sum(nil))}, Logf: func(string) {}}
}

// ended is a Logf that sends the run's end on the channel.
func ended(t *testing.T) (func(string), chan string) {
	ch := make(chan string, 1)
	return func(c string) {
		t.Log(c)
		for _, o := range []string{ooni.RunOK, ooni.RunFailed, ooni.RunTimeout, ooni.RunCancelled} {
			if c == "ooni_svc_run_"+o {
				ch <- o
			}
		}
	}, ch
}

// TestRunThroughFD starts the real program path: the open, hash-checked file through
// /proc/self/fd, each experiment of the groups in order, reports 0640, the run record; signal
// exits 3, so the run is failed. No upload consent: every start carries -n.
func TestRunThroughFD(t *testing.T) {
	p := installSelf(t)
	clk := clock.New(nil, nil)
	reports := t.TempDir()
	logf, end := ended(t)
	r := &Runner{Program: p, Reports: reports, Home: t.TempDir(), Clock: clk, Start: ExecStarter(p.Dir, clk), Logf: logf}
	id, refused := r.Begin(context.Background(), Request{Op: OpRun, Groups: []string{ooni.GroupIM}})
	if refused != "" {
		t.Fatal(refused)
	}
	<-end
	f := ooni.Folder{Path: reports}
	runs, err := f.Runs(10)
	if err != nil || len(runs) != 1 || runs[0].ID != id || runs[0].Outcome != ooni.RunFailed {
		t.Fatalf("%v %+v", err, runs)
	}
	ms, err := f.Measurements(runs[0])
	if err != nil || len(ms) != 4 {
		t.Fatalf("%v %d", err, len(ms))
	}
	for _, e := range []string{"whatsapp", "telegram", "signal", "facebook_messenger"} {
		fi, err := os.Stat(filepath.Join(reports, ooni.ReportName(id, e)))
		if err != nil || fi.Mode().Perm() != reportMode {
			t.Fatalf("%s: %v %v", e, err, fi)
		}
		args, _ := os.ReadFile(filepath.Join(reports, ooni.ReportName(id, e)+".args")) // #nosec G304 -- test folder
		if !strings.Contains(" "+string(args)+" ", " -n ") || !strings.HasPrefix(string(args), "--yes ") {
			t.Fatalf("%s started with %q", e, args)
		}
	}
}

// TestRunRefusesChangedProgram: a program that is not the pinned one does not start.
func TestRunRefusesChangedProgram(t *testing.T) {
	p := installSelf(t)
	p.Asset.SHA256 = strings.Repeat("0", 64)
	started := false
	r := &Runner{Program: p, Reports: t.TempDir(), Home: t.TempDir(), Clock: clock.New(nil, nil), Logf: func(string) {},
		Start: func(context.Context, *os.File, []string) int { started = true; return 0 }}
	if _, refused := r.Begin(context.Background(), Request{Op: OpRun, Groups: []string{ooni.GroupIM}}); refused != refusedNoProg || started {
		t.Fatalf("refused %q started %v", refused, started)
	}
}

// TestOneRunAtATime: a second request while a run is in progress is busy; Stop ends the run
// (the consent withdrawn) and its record says cancelled.
func TestOneRunAtATime(t *testing.T) {
	p := installSelf(t)
	release := make(chan struct{})
	reports := t.TempDir()
	clk := fake.New(time.Date(2026, 12, 6, 3, 30, 0, 0, time.UTC), nil)
	logf, end := ended(t)
	r := &Runner{Program: p, Reports: reports, Home: t.TempDir(), Clock: clk, Logf: logf,
		Start: func(ctx context.Context, _ *os.File, _ []string) int {
			select {
			case <-ctx.Done():
			case <-release:
			}
			return 0
		}}
	if _, refused := r.Begin(context.Background(), Request{Op: OpRun, Groups: []string{ooni.GroupWebsites}}); refused != "" {
		t.Fatal(refused)
	}
	for _, g := range []string{ooni.GroupWebsites, ooni.GroupIM} {
		clk.Advance(time.Second) // another second: only the run in progress refuses
		if _, refused := r.Begin(context.Background(), Request{Op: OpRun, Groups: []string{g}}); refused != refusedBusy {
			t.Fatalf("a second run: %q", refused)
		}
	}
	r.Stop()
	<-end
	close(release)
	runs, _ := ooni.Folder{Path: reports}.Runs(10)
	if len(runs) != 1 || runs[0].Outcome != ooni.RunCancelled {
		t.Fatalf("%+v", runs)
	}
}

// TestRunTimeBound: the 2 h bound ends a run that does not end by itself.
func TestRunTimeBound(t *testing.T) {
	p := installSelf(t)
	reports := t.TempDir()
	clk := fake.New(time.Date(2026, 12, 6, 3, 30, 0, 0, time.UTC), nil)
	started := make(chan struct{}, 1)
	logf, end := ended(t)
	r := &Runner{Program: p, Reports: reports, Home: t.TempDir(), Clock: clk, Logf: logf,
		Start: func(ctx context.Context, _ *os.File, _ []string) int { started <- struct{}{}; <-ctx.Done(); return -1 }}
	if _, refused := r.Begin(context.Background(), Request{Op: OpRun, Groups: []string{ooni.GroupWebsites}}); refused != "" {
		t.Fatal(refused)
	}
	<-started
	clk.Advance(runBound + time.Second)
	<-end
	runs, _ := ooni.Folder{Path: reports}.Runs(10)
	if len(runs) != 1 || runs[0].Outcome != ooni.RunTimeout {
		t.Fatalf("%+v", runs)
	}
}
