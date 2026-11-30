package config

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"

	"nmb/internal/config/schema"
	"nmb/internal/testbed/reserved"
)

// TestUnreadableRefusesSave: a symlink, a FIFO, two links, over 1 MiB: state unreadable, the
// failsafe values, every save refused, the link never followed (F04a-R05, KF-0279, C01-R06).
func TestUnreadableRefusesSave(t *testing.T) {
	cases := map[string]func(b *bed){
		"symlink": func(b *bed) {
			target := filepath.Join(b.t.TempDir(), "elsewhere")
			if err := os.WriteFile(target, []byte("[web]\nport = 1234\n"), 0o600); err != nil {
				b.t.Fatal(err)
			}
			if err := os.Symlink(target, b.file()); err != nil {
				b.t.Fatal(err)
			}
		},
		"fifo": func(b *bed) {
			if err := syscall.Mkfifo(b.file(), 0o600); err != nil {
				b.t.Fatal(err)
			}
		},
		"two-links": func(b *bed) {
			b.write("[web]\nport = 1234\n")
			if err := os.Link(b.file(), filepath.Join(b.confDir, "other")); err != nil {
				b.t.Fatal(err)
			}
		},
		"too-large": func(b *bed) { b.write("[web]\n" + strings.Repeat("#", MaxFileBytes)) },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			b := newBed(t)
			setup(b)
			s := b.open()
			st, reason := s.Snapshot().State()
			if st != StateUnreadable || reason == "" {
				t.Fatalf("state %s %q", st, reason)
			}
			if got := get(t, s, "web.port"); got == "1234" {
				t.Fatal("an unreadable file's value was used")
			}
			if f := get(t, s, "usb_import.enabled"); f != "false" {
				t.Fatalf("failsafe of usb_import.enabled %q", f)
			}
			_, err := s.Writer("api").Update(context.Background(), []Change{{Key: "web.port", Op: OpSet, Value: "9000"}})
			if codeOf(err) != codeNoFile {
				t.Fatalf("save over an unreadable file: %v", err)
			}
		})
	}
}

// TestSymlinkTargetUntouched: a save never writes through a link at the path.
func TestSymlinkTargetUntouched(t *testing.T) {
	b := newBed(t)
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, b.file()); err != nil {
		t.Fatal(err)
	}
	s := b.open()
	_, _ = s.Writer("api").Update(context.Background(), []Change{{Key: "web.port", Op: OpSet, Value: "9000"}})
	if data, _ := os.ReadFile(target); string(data) != "x" { // #nosec G304 -- the test's own file
		t.Fatal("the link target was written")
	}
}

// holdLock takes the lock file as another process would (flock on its own descriptor).
func holdLock(t *testing.T, b *bed) func() {
	t.Helper()
	fd, err := syscall.Open(filepath.Join(b.confDir, LockName), syscall.O_RDWR|syscall.O_CREAT|syscall.O_CLOEXEC, 0o660)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	return func() { _ = syscall.Close(fd) }
}

// TestLockWaitBounded: a held lock makes the save wait on the clock for at most LockWait, then
// refuse with save_failed and write nothing (C01-R05, KF-0086).
func TestLockWaitBounded(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	s := b.open()
	release := holdLock(t, b)
	defer release()
	done := make(chan error, 1)
	go func() {
		_, err := s.Writer("api").Update(context.Background(), []Change{{Key: "web.port", Op: OpSet, Value: "9000"}})
		done <- err
	}()
	// the timeout and the retry ticker are pending before the clock moves
	if err := b.clock.BlockUntilPending(2, 0); err != nil {
		t.Fatal(err)
	}
	b.clock.Advance(LockWait)
	if err := <-done; codeOf(err) != codeSaveFail || reasonOf(err) != "busy" {
		t.Fatalf("after the wait: %v", err)
	}
	if b.read() != "[web]\nport = 8080\n" {
		t.Fatal("written without the lock")
	}
}

// TestLockReleasedThenSaved: the save goes on once the other writer lets go.
func TestLockReleasedThenSaved(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	s := b.open()
	release := holdLock(t, b)
	done := make(chan error, 1)
	go func() {
		_, err := s.Writer("api").Update(context.Background(), []Change{{Key: "web.port", Op: OpSet, Value: "9000"}})
		done <- err
	}()
	if err := b.clock.BlockUntilPending(2, 0); err != nil {
		t.Fatal(err)
	}
	release()
	b.clock.Advance(lockRetry)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if get(t, s, "web.port") != "9000" {
		t.Fatal("not saved after the lock was released")
	}
}

// TestManySavesFileAlwaysParses: many writers in turns; every value stays and the file parses
// without a reader issue (T-01, REQ-TS-0153, REQ-CL-0346, REQ-RM-1216).
func TestManySavesFileAlwaysParses(t *testing.T) {
	b := newBed(t)
	s := b.open()
	keys := []string{"collector.interval_min", "speedtest.ookla_interval_min", "web.port", "iperf.duration"}
	var wg sync.WaitGroup
	for i, key := range keys {
		wg.Add(1)
		go func() {
			defer wg.Done()
			saveRounds(t, s, b.tab, key, i)
		}()
	}
	wg.Wait()
	after := b.open()
	if issues := fileIssues(after); len(issues) != 0 {
		t.Fatalf("issues after many saves: %+v\n%s", issues, b.read())
	}
	for i, key := range keys {
		k, _ := b.tab.Lookup(key)
		if want := strconv.Itoa(int(k.Min.Value) + i + 4); get(t, after, key) != want {
			t.Errorf("%s = %s, want %s", key, get(t, after, key), want)
		}
	}
}

// saveRounds saves key five times, from its minimum plus offset upwards.
func saveRounds(t *testing.T, s *Store, tab *schema.Table, key string, offset int) {
	k, _ := tab.Lookup(key)
	for round := 0; round < 5; round++ {
		v := strconv.Itoa(int(k.Min.Value) + offset + round)
		if _, err := s.Writer("api").Update(context.Background(), []Change{{Key: key, Op: OpSet, Value: v}}); err != nil {
			t.Errorf("%s: %v", key, err)
			return
		}
	}
}

// TestSecretNeverInErrorOrSnapshotText: a refused or saved secret never appears in an error,
// an event or a formatted snapshot value (C01-R04, QB 7).
func TestSecretNeverInErrorOrSnapshotText(t *testing.T) {
	b := newBed(t)
	s := b.open()
	secret := "1:" + reserved.Token(7) + "-made-up"
	if _, err := s.Writer("api").Update(context.Background(), []Change{{Key: "telegram.token", Op: OpSet, Value: secret}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Snapshot().Get("telegram.token"); ok {
		t.Fatal("Get gave a secret")
	}
	sec := s.Snapshot().Secret("telegram.token")
	if sec.Reveal() != secret || strings.Contains(sec.String(), reserved.TokenPrefix) {
		t.Fatal("secret accessor wrong")
	}
	_, err := s.Writer("bot").Update(context.Background(), []Change{{Key: "telegram.token", Op: OpSet, Value: secret + "x"}})
	if err == nil || strings.Contains(err.Error(), reserved.TokenPrefix) {
		t.Fatalf("error %v", err)
	}
	for _, e := range b.events {
		if strings.Contains(strings.Join(e.Keys, ","), reserved.TokenPrefix) {
			t.Fatal("secret in an event")
		}
	}
}

// TestUserAgentSetRemovesModeLine: a native set of user_agent removes the Python mode line in
// the same save (brief 3.9).
func TestUserAgentSetRemovesModeLine(t *testing.T) {
	b := newBed(t)
	b.write("[speedtest]\nuser_agent_mode = preset\nuser_agent = Old/1.0\n")
	s := b.open()
	if _, err := s.Writer("api").Update(context.Background(), []Change{{Key: "speedtest.user_agent", Op: OpSet, Value: "Example/2.0 (test)"}}); err != nil {
		t.Fatal(err)
	}
	if got := b.read(); strings.Contains(got, "user_agent_mode") || !strings.Contains(got, "user_agent = Example/2.0 (test)") {
		t.Fatalf("file:\n%s", got)
	}
}

// TestNormalisedForPython: a file Python's strict parser refuses (a repeated section, a line
// before the first header) is written in the form it reads, with the values kept.
func TestNormalisedForPython(t *testing.T) {
	b := newBed(t)
	b.write("stray = 1\n[web]\nport = 8080\n[logging]\nlevel = INFO\n[web]\nhost = 127.0.0.1\n")
	s := b.open()
	res, err := s.Writer("api").Update(context.Background(), []Change{{Key: "web.port", Op: OpSet, Value: "9000"}})
	if err != nil || !res.Normalised {
		t.Fatalf("%+v %v", res, err)
	}
	after := b.open()
	if len(fileIssues(after)) != 0 || get(t, after, "web.host") != "127.0.0.1" || get(t, after, "web.port") != "9000" {
		t.Fatalf("normalised file:\n%s\n%+v", b.read(), after.Snapshot().Issues())
	}
}

// TestDefaultsTypedByChecker: every default of the table passes its own type check, so a
// default is never a value the reader would refuse (REQ-CT-0008).
func TestDefaultsPassTheirCheck(t *testing.T) {
	tab := schema.Load()
	for _, k := range tab.Keys() {
		d, ok := k.Effective()
		if k.Status != schema.StatusActive || !ok || d == "" {
			continue
		}
		l := load(tab, []byte("["+k.Section+"]\n"+k.Key+" = "+d+"\n"), OriginNative)
		for _, is := range l.issues {
			if is.Key == k.Name { // other generated keys are missing from this one-key file
				t.Errorf("%s default %q: %s", k.Name, d, is.Code)
			}
		}
	}
}
