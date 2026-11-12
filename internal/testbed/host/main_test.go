package host

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func writeFile(tb testing.TB, dir, name string) {
	tb.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("left"), 0o600); err != nil {
		tb.Fatalf("writing %s: %v", name, err)
	}
}

func homeDir(tb testing.TB) string {
	tb.Helper()
	h, err := os.UserHomeDir()
	if err != nil {
		tb.Fatalf("home: %v", err)
	}
	return h
}

// KF-0290, REQ-RM-1058, REQ-TS-0003: a test binary whose test leaves a file in HOME exits non-zero
// and names the file. The binary is this one, re-executed; nothing is built at test time.
func TestMainFailsOnFileLeftInHome(t *testing.T) {
	res := ReExec(t, "leak-home", func(tb testing.TB) { writeFile(tb, homeDir(tb), "leak-home.txt") })
	if res.ExitCode == 0 || !bytes.Contains(res.Stderr, []byte("leak-home.txt (4 bytes)")) {
		t.Fatalf("child %s, stderr %q; want a failure naming leak-home.txt", res.ExitText(), res.Stderr)
	}
}

func TestMainFailsOnFileLeftInTmpdir(t *testing.T) {
	res := ReExec(t, "leak-tmp", func(tb testing.TB) { writeFile(tb, os.TempDir(), "leak-tmp.txt") })
	if res.ExitCode == 0 || !bytes.Contains(res.Stderr, []byte("leak-tmp.txt")) {
		t.Fatalf("child %s, stderr %q; want a failure naming leak-tmp.txt", res.ExitText(), res.Stderr)
	}
}

// 5.2.6 (round 2 finding): in a child the point pipes (fds 3 and 4) are close-on-exec, so a
// program the child runs, or a grandchild that outlives it, does not inherit them and keep the
// parent's Wait from returning. Before the fix both had no FD_CLOEXEC.
func TestChildPointPipesCloseOnExec(t *testing.T) {
	res := ReExec(t, "cloexec", func(tb testing.TB) {
		for _, fd := range []int{pointWriteFD, pointAckFD} {
			flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0)
			if errno != 0 || flags&syscall.FD_CLOEXEC == 0 {
				tb.Errorf("fd %d: flags %#x, errno %v; want FD_CLOEXEC", fd, flags, errno)
			}
		}
	})
	if res.ExitCode != 0 {
		t.Fatalf("child %s, stderr %q", res.ExitText(), res.Stderr)
	}
}

// KF-0290, 5.2.2 point 1: GOTMPDIR is checked like HOME and TMPDIR. A file a test leaves at the top
// of GOTMPDIR (beside the t.TempDir folders, which the testing package removes) fails the binary.
// Before the check covered GOTMPDIR the child passed and the file was removed unseen.
func TestMainFailsOnFileLeftInGotmpdir(t *testing.T) {
	res := ReExec(t, "leak-gotmp", func(tb testing.TB) {
		// t.TempDir is <GOTMPDIR>/<test pattern><n>/<nnn> (testing.go), so two levels up is the
		// binary's own GOTMPDIR (TestMainGivesTempDirOwnGotmp checks where it lies).
		writeFile(tb, filepath.Dir(filepath.Dir(tb.TempDir())), "leak-gotmp.txt")
	})
	if res.ExitCode == 0 || !bytes.Contains(res.Stderr, []byte("leak-gotmp.txt (4 bytes)")) {
		t.Fatalf("child %s, stderr %q; want a failure naming leak-gotmp.txt", res.ExitText(), res.Stderr)
	}
}

// KF-0290 (the crash-report and bundle fallback in its Go form): a test that writes through
// os.UserCacheDir or os.UserConfigDir lands in the private XDG folders, which are checked like
// HOME. Before the fix the child passed and the file was removed unseen.
func TestMainFailsOnFileLeftInXDGFolders(t *testing.T) {
	for _, c := range []struct {
		role string
		dir  func() (string, error)
	}{{"leak-xdg-cache", os.UserCacheDir}, {"leak-xdg-config", os.UserConfigDir}} {
		res := ReExec(t, c.role, func(tb testing.TB) {
			d, err := c.dir()
			if err != nil {
				tb.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(d, "nmb"), 0o700); err != nil {
				tb.Fatal(err)
			}
			writeFile(tb, filepath.Join(d, "nmb"), "crash.json")
		})
		if res.ExitCode == 0 || !bytes.Contains(res.Stderr, []byte("crash.json (4 bytes)")) {
			t.Errorf("%s: child %s, stderr %q; want a failure naming crash.json", c.role, res.ExitText(), res.Stderr)
		}
	}
}

// Two test binaries run at once with one shared inherited TMPDIR: only the one that leaks fails,
// and the shared folder is empty afterwards.
func TestMainIsolatesConcurrentBinaries(t *testing.T) {
	shared := t.TempDir()
	leak := Start(t, "leaker", func(tb testing.TB) { writeFile(tb, homeDir(tb), "mine.txt") }, WithTmp(shared))
	clean := Start(t, "clean", func(tb testing.TB) { _ = tb.TempDir() }, WithTmp(shared))
	rl, rc := leak.Wait(), clean.Wait()
	if rl.ExitCode == 0 {
		t.Errorf("the leaking binary passed: %s %q", rl.ExitText(), rl.Stderr)
	}
	if rc.ExitCode != 0 {
		t.Errorf("the clean binary failed: %s %q", rc.ExitText(), rc.Stderr)
	}
	entries, err := os.ReadDir(shared)
	if err != nil || len(entries) != 0 {
		t.Errorf("shared TMPDIR after both: %v, %v", entries, err)
	}
}

// t.TempDir lies in the binary's own GOTMPDIR, not in the inherited folders.
func TestMainGivesTempDirOwnGotmp(t *testing.T) {
	td := t.TempDir()
	gotmp := filepath.Dir(filepath.Dir(td))
	if filepath.Base(gotmp) != "g" || !strings.HasPrefix(filepath.Base(filepath.Dir(gotmp)), "t") {
		t.Fatalf("t.TempDir %s is not under the binary's private gotmp folder", td)
	}
	if !under(os.TempDir(), filepath.Dir(gotmp)) || !under(homeDir(t), filepath.Dir(gotmp)) {
		t.Fatalf("TMPDIR %s or HOME %s not in the private folder %s", os.TempDir(), homeDir(t), filepath.Dir(gotmp))
	}
}

func TestGuardFailsOnFileInHome(t *testing.T) {
	rec := NewRecorder(t)
	rec.Run(func(tb testing.TB) {
		Guard(tb)
		writeFile(tb, homeDir(tb), "guard-home.txt")
	})
	if errs := rec.Errors(); len(errs) != 1 || !strings.Contains(errs[0], "guard-home.txt") {
		t.Fatalf("failures %v, want one naming guard-home.txt", errs)
	}
}

func TestGuardFailsOnFileInTmpdir(t *testing.T) {
	rec := NewRecorder(t)
	rec.Run(func(tb testing.TB) {
		Guard(tb)
		writeFile(tb, os.TempDir(), "guard-tmp.txt")
	})
	if errs := rec.Errors(); len(errs) != 1 || !strings.Contains(errs[0], "guard-tmp.txt") {
		t.Fatalf("failures %v, want one naming guard-tmp.txt", errs)
	}
}

func TestGuardPassesTempDir(t *testing.T) {
	rec := NewRecorder(t)
	rec.Run(func(tb testing.TB) {
		Guard(tb)
		writeFile(tb, tb.TempDir(), "kept-in-tempdir.txt")
	})
	if rec.Failed() {
		t.Fatalf("a file in t.TempDir failed the guard: %v", rec.Errors())
	}
}

// The t.Setenv refusal in a parallel test is a test-bed error, never a pass.
func TestGuardRefusedInParallelTest(t *testing.T) {
	t.Parallel()
	rec := NewRecorder(t)
	rec.Run(func(tb testing.TB) { Guard(tb) })
	errs := rec.Errors()
	if !rec.WasFatal() || len(errs) != 1 || !strings.Contains(errs[0], "cannot guard a parallel test") {
		t.Fatalf("failures %v (fatal %v), want the parallel refusal", errs, rec.WasFatal())
	}
}

// F-04a T-02: the child runs the role's function, its output and exit status come back.
func TestReExecRunsRole(t *testing.T) {
	ok := ReExec(t, "say", func(testing.TB) { fmt.Println("child-says-hello") })
	exit := ReExec(t, "exit-three", func(testing.TB) { os.Exit(3) })
	fail := ReExec(t, "fail", func(tb testing.TB) { tb.Error("child failure") })
	if ok.ExitCode != 0 || !bytes.Contains(ok.Stdout, []byte("child-says-hello")) {
		t.Errorf("say: %s %q", ok.ExitText(), ok.Stdout)
	}
	if exit.ExitCode != 3 {
		t.Errorf("exit-three: %s", exit.ExitText())
	}
	if fail.ExitCode != 1 || !bytes.Contains(fail.Stdout, []byte("child failure")) {
		t.Errorf("fail: %s %q", fail.ExitText(), fail.Stdout)
	}
	if InChild() {
		t.Fatal("the parent thinks it is a child")
	}
}

// F-04b T-SNAP-1: the parent kills the child at the named point; what follows never runs.
func TestKillAtPoint(t *testing.T) {
	res := ReExec(t, "snapshot", func(testing.TB) {
		Point("before")
		fmt.Println("passed-before")
		Point("during-snapshot")
		fmt.Println("passed-during")
	}, KillAt("during-snapshot"))
	if !res.Killed || res.Point != "during-snapshot" {
		t.Fatalf("child %s; want killed at during-snapshot", res.ExitText())
	}
	if !bytes.Contains(res.Stdout, []byte("passed-before")) || bytes.Contains(res.Stdout, []byte("passed-during")) {
		t.Fatalf("child output %q", res.Stdout)
	}
}

func TestReExecBadRoleRefused(t *testing.T) {
	rec := NewRecorder(t)
	rec.Run(func(tb testing.TB) { _ = ReExec(tb, "Bad Role", func(testing.TB) {}) })
	if !rec.WasFatal() {
		t.Fatal("a role outside the allowed form was accepted")
	}
}

// REQ-CT-0017: a seeded secret in a captured log, an error or a watched buffer fails the test,
// and the failure message never prints the secret.
func TestSecretInLogFails(t *testing.T) {
	rec := NewRecorder(t)
	var tok string
	rec.Run(func(tb testing.TB) {
		s := Secrets(tb)
		tok = s.New()
		var log bytes.Buffer
		s.WatchBuffer("component log", &log)
		fmt.Fprintf(&log, "login with %s\n", tok)
		s.CheckError("error text", errors.New("refused key "+tok))
		s.Check("event", []byte("nothing here"))
	})
	errs := rec.Errors()
	if len(errs) != 2 {
		t.Fatalf("failures %v, want the error text and the watched log", errs)
	}
	for _, e := range errs {
		if strings.Contains(e, tok) {
			t.Fatalf("the failure message prints the secret: %q", e)
		}
	}
}

// REQ-CT-0017, REQ-WP-0039: the secrets are made up and say so.
func TestSecretsAreFake(t *testing.T) {
	s := Secrets(t)
	a, b := s.New(), s.New()
	if a == b || !strings.HasPrefix(a, "test-token-") || len(a) != len("test-token-")+16 {
		t.Fatalf("secrets %q %q", a, b)
	}
}

// O-F04-203, REQ-CT-0017: secrets are seeded per test (two tests get different values, the same
// test the same ones again), their random part spells no vowel word, and a truncated or
// reformatted leak fails like a whole one. Before the fix every test got test-token-000…01 and
// only the whole string was found.
func TestSecretLeakFoundInPart(t *testing.T) {
	first := map[string]string{}
	for _, name := range []string{"a", "b", "a"} {
		t.Run(name, func(t *testing.T) {
			tok := Secrets(t).New()
			if prev, ok := first[t.Name()]; ok && prev != tok {
				t.Errorf("the same test got %q, then %q", prev, tok)
			}
			first[t.Name()] = tok
			if strings.ContainsAny(tok[len("test-token-"):], "aeiouAEIOU01lo") {
				t.Errorf("random part %q holds vowels or look-alikes", tok)
			}
		})
	}
	if first[t.Name()+"/a"] == first[t.Name()+"/b"] {
		t.Fatal("two tests got the same secret")
	}
	part := func(tok string) string { return tok[len("test-token-"):] }
	for _, leak := range []func(string) string{
		func(tok string) string { return tok[:len("test-token-")+8] },
		func(tok string) string { return strings.ToUpper(part(tok)) },
		func(tok string) string { return "…" + part(tok)[6:] },
	} {
		rec := NewRecorder(t)
		rec.Run(func(tb testing.TB) {
			s := Secrets(tb)
			s.Check("log", []byte("line "+leak(s.New())+" end"))
		})
		if !rec.Failed() {
			t.Errorf("a partial leak was not found")
		}
	}
	rec := NewRecorder(t)
	rec.Run(func(tb testing.TB) {
		s := Secrets(tb)
		tok := s.New()
		s.Check("log", []byte("test-token- and "+part(tok)[:secretWindow-1]))
	})
	if rec.Failed() {
		t.Fatal("the fixed prefix or fewer than 8 characters counted as a leak")
	}
}

// 5.2.5: NMB_* and proxy variables are cleared, and a read of a name the test did not set fails.
func TestEnvClearsAndRefusesUnsetReads(t *testing.T) {
	t.Setenv("NMB_SAMPLE_KNOB", "from-the-shell")
	t.Setenv("HTTPS_PROXY", "http://proxy.example.test:3128")
	rec := NewRecorder(t)
	var got, unset string
	var okSet, okUnset bool
	rec.Run(func(tb testing.TB) {
		e := Env(tb)
		e.Set("NMB_SAMPLE_KNOB", "from-the-test")
		got, okSet = e.Lookup("NMB_SAMPLE_KNOB")
		unset, okUnset = e.Lookup("NMB_OTHER")
	})
	if _, still := os.LookupEnv("HTTPS_PROXY"); still {
		t.Error("HTTPS_PROXY still set in the process")
	}
	if !okSet || got != "from-the-test" || okUnset || unset != "" {
		t.Errorf("lookups %q %v, %q %v", got, okSet, unset, okUnset)
	}
	if errs := rec.Errors(); len(errs) != 1 || !strings.Contains(errs[0], "NMB_OTHER") {
		t.Errorf("failures %v, want one for NMB_OTHER", errs)
	}
}
