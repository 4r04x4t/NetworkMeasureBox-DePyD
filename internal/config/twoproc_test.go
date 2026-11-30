package config

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	nmbclock "nmb/internal/clock"
	"nmb/internal/config/schema"
	"nmb/internal/statefile"
	"nmb/internal/testbed/host"
)

// procRounds is how many saves each process makes: enough that two unlocked read-modify-write
// cycles overlap and lose a value.
const procRounds = 40

// procKeys are the keys of the two processes, one each.
var procKeys = map[string]string{"saver-a": "collector.interval_min", "saver-b": "iperf.duration"}

// procDirs are the folders the two processes share, below the folder the parent gives them
// (host.WithTmp); a child's own TMPDIR is <that folder>/t<random>/t (host.Main's private folders).
func procDirs(base string) (string, string) {
	return filepath.Join(base, "conf"), filepath.Join(base, "ver")
}

// procSaver is one child: it opens its own Store on the shared folders and saves its key
// procRounds times. The clock is the real one: the lock wait is between two real processes.
func procSaver(role string) func(testing.TB) {
	return func(tb testing.TB) {
		conf, ver := procDirs(filepath.Dir(filepath.Dir(os.TempDir())))
		rule := statefile.DirRule{UID: me(), GID: statefile.AnyGroup}
		s, err := Open(Options{ConfigDir: conf, ConfigRule: rule, VersionsDir: ver, VersionsRule: rule, UID: me(),
			GID: statefile.AnyGroup, Clock: nmbclock.New(nil, nil), Table: schema.Load(), Origin: OriginNative,
			MaxVersions: 2})
		if err != nil {
			tb.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		key := procKeys[role]
		k, _ := s.opts.Table.Lookup(key)
		for i := range procRounds {
			v := strconv.Itoa(int(k.Min.Value) + i%10)
			if err := saveRetryBusy(s, key, v); err != nil {
				tb.Fatalf("round %d: %v", i, err)
			}
		}
		if err := saveRetryBusy(s, key, strconv.Itoa(int(k.Min.Value)+11)); err != nil {
			tb.Fatal(err)
		}
	}
}

// TestTwoProcessesSave (T-01, REQ-TS-0153, REQ-TS-0274, REQ-CL-0346): two processes, each with
// its own Store, save different keys at the same time; the flock on nmb.conf.lock serialises
// them, so neither loses the other's value and the file always parses.
func TestTwoProcessesSave(t *testing.T) {
	shared := t.TempDir()
	conf, ver := procDirs(shared)
	for _, d := range []string{conf, ver} {
		if err := os.Mkdir(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	a := host.Start(t, "saver-a", procSaver("saver-a"), host.WithTmp(shared))
	bc := host.Start(t, "saver-b", procSaver("saver-b"), host.WithTmp(shared))
	for _, c := range []*host.Child{a, bc} {
		if res := c.Wait(); res.ExitCode != 0 || res.Err != nil {
			t.Fatalf("child: %d %v\n%s%s", res.ExitCode, res.Err, res.Stdout, res.Stderr)
		}
	}
	b := newBed(t)
	b.confDir, b.verDir = conf, ver
	s := b.open()
	if issues := fileIssues(s); len(issues) != 0 {
		t.Fatalf("issues %+v", issues)
	}
	for _, key := range procKeys {
		k, _ := b.tab.Lookup(key)
		if want := strconv.Itoa(int(k.Min.Value) + 11); get(t, s, key) != want {
			t.Errorf("%s = %s, want %s: a save of the other process was lost", key, get(t, s, key), want)
		}
	}
}

// busyRetries bounds how often a child repeats a save whose lock wait ran out: on a loaded PC
// the other process may hold the lock longer than LockWait, which is the honest refusal
// save_failed (reason busy), not a lost value.
const busyRetries = 20

// saveRetryBusy saves key = v, repeating a save refused only because the lock stayed busy.
func saveRetryBusy(s *Store, key, v string) error {
	var err error
	for range busyRetries {
		_, err = s.Writer("api").Update(context.Background(), []Change{{Key: key, Op: OpSet, Value: v}})
		var ve *ValidationError
		if !errors.As(err, &ve) || len(ve.Issues) == 0 || ve.Issues[0].Details["reason"] != "busy" {
			return err
		}
	}
	return err
}
