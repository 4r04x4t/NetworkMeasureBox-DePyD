package log

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func cleared(cs []Cleared) map[string]Cleared {
	out := map[string]Cleared{}
	for _, c := range cs {
		out[c.Item] = c
	}
	return out
}

func plant(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("not the log's\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// T-C03-52 (T-LOG-11; C03-R05, PF-15, PF-16, PF-17, PF-33, KF-0143): log.purge scope all clears
// the ring, the file, the copies, the tail and tail.pending item by item; a file the library did
// not register is left; a component that was not running is purged at its next start through
// C-08's marker.
func TestPurgeAll(t *testing.T) {
	f := compFolders(t, "netd")
	b := newBed(t, func(o *Options) { o.Settings.MaxBytes = 64 << 10 })
	l := b.logger(CompNetd(), f.options(1, ramFS(48<<20)))
	for i := range 600 {
		l.Warn("fill", strings.Repeat("p", 200), Int("i", int64(i)))
	}
	b.waitFor("a rotation", func() bool { return b.core.count.rotations.Load() > 0 })
	b.clk.Advance(TailEvery) // the tail's timer flush
	b.waitFor("the tail flush", func() bool { return l.st.tail.ops.Load() > 0 })
	plant(t, f.logPath, "foreign.log")
	plant(t, f.persistPath, "foreign.log")
	plant(t, f.runPath, pendingFile)
	out, err := l.Purge(ScopeAll)
	if err != nil {
		t.Fatal(err)
	}
	c := cleared(out)
	if c[ItemRing].Count < 600 || c[ItemFile].Count != 1 || c[ItemFile].Bytes == 0 || c[ItemRotated].Count < 1 ||
		c[ItemTail].Count < 2 || c[ItemTail].Bytes == 0 {
		t.Errorf("cleared: %+v", out)
	}
	for _, dir := range []string{f.logPath, f.persistPath} {
		if names := fileNames(t, dir); len(names) != 1 || names["foreign.log"] == 0 {
			t.Errorf("%s after the purge: %v", dir, names)
		}
	}
	if _, err := os.Stat(filepath.Join(f.runPath, pendingFile)); !os.IsNotExist(err) {
		t.Errorf("tail.pending after the purge: %v", err)
	}
	if n := len(b.lines("fill")); n != 0 {
		t.Errorf("the ring holds %d lines after the purge", n)
	}
	b.core.Close()
	marker := &markers{pending: map[string]string{"netd": ScopeAll}}
	b2 := newBed(t)
	opts := f.options(1, ramFS(48<<20))
	opts.Purges = marker
	b2.logger(CompNetd(), opts)
	if marker.done["netd"] == nil {
		t.Error("the purge marked while netd was not running was not done at its start")
	}
}

// markers is C-08's purge marker verb as the tests see it.
type markers struct {
	pending map[string]string
	done    map[string][]Cleared
}

func (m *markers) PendingPurge(c Component) (string, bool) {
	s, ok := m.pending[c.String()]
	return s, ok
}

func (m *markers) PurgeDone(c Component, cs []Cleared) {
	if m.done == nil {
		m.done = map[string][]Cleared{}
	}
	m.done[c.String()] = cs
	delete(m.pending, c.String())
}

// T-C03-53 (REQ-TS-0091, REQ-CL-0252, REQ-RE-0036): the storage guard's order: rotated copies
// first, oldest first, then an active file over 1 MiB, emptied by its own writer, which keeps
// writing; an active file at or below 1 MiB is left.
func TestGuardOrder(t *testing.T) {
	f := compFolders(t, "netd")
	b := newBed(t, func(o *Options) { o.Settings.MaxBytes, o.Settings.BackupCount = 2<<20, 2 })
	l := b.logger(CompNetd(), f.options(1, ramFS(48<<20)))
	if out, _ := l.Purge(ScopeOversized); cleared(out)[ItemFile].Count != 0 {
		t.Fatalf("oversized with a small active file: %+v", out)
	}
	text := strings.Repeat("g", 1000)
	for i := range 5000 {
		l.Info("fill", text, Int("i", int64(i)))
		if i%500 == 0 {
			l.st.file.ask(fileCmd{}) // written up to here: no line dropped by the queue
		}
	}
	l.st.file.ask(fileCmd{})
	b.waitFor("two rotations", func() bool { return b.core.count.rotations.Load() >= 2 })
	out, err := l.Purge(ScopeRotated)
	if err != nil || cleared(out)[ItemRotated].Count != 2 || cleared(out)[ItemFile].Count != 0 {
		t.Fatalf("rotated: %+v %v", out, err)
	}
	names := fileNames(t, f.logPath)
	if len(names) != 1 || names["netd.jsonl"] == 0 {
		t.Fatalf("after rotated: %v", names)
	}
	if names["netd.jsonl"] <= OversizedBytes {
		t.Fatalf("the active file has %d bytes, the test needs more than 1 MiB", names["netd.jsonl"])
	}
	if out, _ = l.Purge(ScopeOversized); cleared(out)[ItemFile].Count != 1 {
		t.Errorf("oversized with an active file of %d bytes: %+v", names["netd.jsonl"], out)
	}
	for i := range 3 {
		l.Info("after", "still writing", Int("i", int64(i)))
	}
	b.core.Close()
	if !strings.Contains(string(readAll(t, f.logPath)), `"event":"after"`) {
		t.Error("the writer did not keep writing after the purge")
	}
}
