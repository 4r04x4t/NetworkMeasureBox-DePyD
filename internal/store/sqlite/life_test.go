package sqlite

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/store"
)

// lbed is a bed with a persistent folder (RUN/db and PERSIST/db of a throwaway layout).
type lbed struct {
	*bed
	pdir string
}

func newLBed(t *testing.T) *lbed {
	t.Helper()
	b := newBed(t)
	p := filepath.Join(filepath.Dir(b.dir), "persist")
	if err := os.Mkdir(p, 0o700); err != nil {
		t.Fatal(err)
	}
	return &lbed{b, p}
}

func (b *lbed) lopts() Options {
	o := b.opts()
	o.PersistDir = b.pdir
	return o
}

func (b *lbed) lopen(t *testing.T) *Store {
	t.Helper()
	s, err := Open(b.lopts())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func addN(t *testing.T, s *Store, from time.Time, n int, step time.Duration) {
	t.Helper()
	var batch []store.Sample
	for i := range n {
		batch = append(batch, store.Sample{TargetID: 1, TS: from.Add(time.Duration(i) * step), RTTus: store.Some(int64(1000 + i))})
	}
	if _, _, err := s.AddSamples(t.Context(), batch); err != nil {
		t.Fatal(err)
	}
}

func countRows(t *testing.T, path, table string) int64 {
	t.Helper()
	c, err := sq.OpenFlags(path, sq.OPEN_READONLY)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	st, _, err := c.Prepare("SELECT count(*) FROM " + table)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	st.Step()
	return st.ColumnInt64(0)
}

// T-SNAP-8: every committed row is there after Close and reopen; after a reboot (RUN wiped)
// every row up to the last snapshot (the one Close took) comes back from PERSIST.
func TestSnapshotCloseRestore(t *testing.T) {
	b := newLBed(t)
	s := b.lopen(t)
	addN(t, s, t0, 50, time.Second)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, filepath.Join(b.pdir, PersistName), "ping_sample"); n != 50 {
		t.Fatalf("persistent copy has %d samples, want 50", n)
	}
	for _, suf := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(filepath.Join(b.dir, LiveName+suf))
	}
	s2 := b.lopen(t)
	p, err := s2.Samples(t.Context(), store.None[int64](), t0, t0.Add(time.Hour), "", 100)
	if err != nil || len(p.Rows) != 50 {
		t.Fatalf("restored %d samples, %v", len(p.Rows), err)
	}
	if fi, _ := os.Stat(filepath.Join(b.pdir, PersistName)); fi.Mode().Perm() != 0o640 {
		t.Errorf("persistent mode %v", fi.Mode())
	}
}

// T-SNAP-6: the first scheduled snapshot comes 15 min of Mono after open; a wall step of a
// day does not move it.
func TestSnapshotSchedule(t *testing.T) {
	b := newLBed(t)
	s := b.lopen(t)
	addN(t, s, t0, 5, time.Second)
	b.clk.StepWall(24 * time.Hour)
	b.clk.Advance(SnapshotEvery - time.Second)
	if _, err := os.Lstat(filepath.Join(b.pdir, PersistName)); err == nil {
		t.Fatal("snapshot before 15 min")
	}
	b.clk.Advance(time.Second)
	waitFor(t, func() bool {
		h, _ := s.Health(t.Context())
		return h.Snapshot.Result == "ok"
	})
	if n := countRows(t, filepath.Join(b.pdir, PersistName), "ping_sample"); n != 5 {
		t.Fatalf("snapshot has %d samples", n)
	}
}

// T-SNAP-10: a damaged live file is refused and kept with its side files, the persistent copy
// is restored; an orphan -wal is moved aside before a file is created.
func TestDamagedLiveRestoredFromPersist(t *testing.T) {
	b := newLBed(t)
	s := b.lopen(t)
	addN(t, s, t0, 10, time.Second)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(b.dir, LiveName)
	if err := os.WriteFile(live, bytes.Repeat([]byte("x"), 300), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(live+"-wal", []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	s2 := b.lopen(t)
	h, err := s2.Health(t.Context())
	if err != nil || len(h.Refused) != 1 || h.Refused[0].Reason != "foreign_file" {
		t.Fatalf("refused %+v %v", h.Refused, err)
	}
	// the refused set left the RAM disk for PERSIST (O-F04-224)
	for _, suf := range []string{"", "-wal"} {
		if _, err := os.Lstat(filepath.Join(b.pdir, h.Refused[0].Name+suf)); err != nil {
			t.Errorf("refused%s not in PERSIST: %v", suf, err)
		}
		if _, err := os.Lstat(filepath.Join(b.dir, h.Refused[0].Name+suf)); err == nil {
			t.Errorf("refused%s still in RUN", suf)
		}
	}
	p, _ := s2.Samples(t.Context(), store.None[int64](), t0, t0.Add(time.Hour), "", 100)
	if len(p.Rows) != 10 {
		t.Fatalf("restored %d samples, want 10", len(p.Rows))
	}
}

// T-SNAP-13: a newer native file at the persistent path is refused and kept, never restored or
// snapshotted over; the source guard refuses a newer live file.
func TestNewerPersistentRefused(t *testing.T) {
	b := newLBed(t)
	pp := filepath.Join(b.pdir, PersistName)
	c, err := sq.Open(pp)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Exec("PRAGMA application_id=" + strconv.Itoa(AppID) + "; PRAGMA user_version=9; CREATE TABLE x(a)"); err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	before, _ := os.ReadFile(pp) // #nosec G304 -- the test's own folder
	s := b.lopen(t)
	h, _ := s.Health(t.Context())
	if len(h.Refused) != 1 || h.Refused[0].File != "persistent" || h.Refused[0].Reason != "newer_version" {
		t.Fatalf("refused %+v", h.Refused)
	}
	got, _ := os.ReadFile(filepath.Join(b.pdir, h.Refused[0].Name)) // #nosec G304 -- the test's own folder
	if !bytes.Equal(got, before) {
		t.Fatal("newer file not kept")
	}
	if err := sourceGuard(filepath.Join(b.pdir, h.Refused[0].Name)); err == nil {
		t.Fatal("source guard passed a newer file")
	}
}

// T-SNAP-15: a link planted at nmb.db.tmp is removed, never followed.
func TestSnapshotTmpLinkNotFollowed(t *testing.T) {
	b := newLBed(t)
	s := b.lopen(t)
	victim := filepath.Join(filepath.Dir(b.dir), "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(b.pdir, TmpName)); err != nil {
		t.Fatal(err)
	}
	if err := s.Snapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(victim); string(got) != "keep" { // #nosec G304 -- the test's own folder
		t.Fatal("link target written")
	}
	if _, err := os.Lstat(filepath.Join(b.pdir, TmpName)); err == nil {
		t.Fatal("temporary file left")
	}
}

// Destination guard: a foreign file at nmb.db is not renamed over.
func TestSnapshotForeignDestinationKept(t *testing.T) {
	b := newLBed(t)
	s := b.lopen(t)
	pp := filepath.Join(b.pdir, PersistName)
	if err := os.WriteFile(pp, []byte("not ours"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustErrCode(t, s.Snapshot(t.Context()), store.ErrRefused, "foreign_file")
	if got, _ := os.ReadFile(pp); string(got) != "not ours" { // #nosec G304 -- the test's own folder
		t.Fatal("foreign file replaced")
	}
	if _, err := os.Lstat(filepath.Join(b.pdir, TmpName)); err == nil {
		t.Fatal("temporary file left")
	}
}

// T-SNAP-5 (fallback of B1): a writer committing between every backup step makes SQLite restart
// the copy; after SnapshotMaxRestart restarts the attempt ends busy and the old copy stays.
// Without writes during the copy, the copy equals the source.
func TestSnapshotRestartsBusy(t *testing.T) {
	b := newLBed(t)
	s := b.lopen(t)
	addN(t, s, t0, 3000, time.Second)
	s.stepPagesTest = 2
	if err := s.Snapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	pp := filepath.Join(b.pdir, PersistName)
	old, _ := os.ReadFile(pp) // #nosec G304 -- the test's own folder
	i := 0
	s.afterStepHook = func() {
		i++
		addN(t, s, t0.Add(time.Hour+time.Duration(i)*time.Minute), 1, time.Second)
	}
	mustErrCode(t, s.Snapshot(t.Context()), store.ErrRefused, "busy")
	s.afterStepHook = nil
	if i != SnapshotMaxRestart+1 && i < SnapshotMaxRestart {
		t.Fatalf("%d steps before busy", i)
	}
	if got, _ := os.ReadFile(pp); !bytes.Equal(got, old) { // #nosec G304 -- the test's own folder
		t.Fatal("old copy changed")
	}
	if n := countRows(t, pp, "ping_sample"); n != 3000 {
		t.Fatalf("copy has %d samples", n)
	}
}

// T-MODE-1: readonly while the store runs gives store_running; with the store stopped it opens
// only the persistent copy, refuses writes, and on a missing file creates nothing. verify on the
// box's own folder is refused before any open.
func TestModes(t *testing.T) {
	b := newLBed(t)
	s := b.lopen(t)
	addN(t, s, t0, 3, time.Second)
	ro := b.lopts()
	ro.Mode = ModeReadonly
	_, err := Open(ro)
	mustErrCode(t, err, store.ErrUnavailable, "store_running")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := Open(ro)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.Samples(t.Context(), store.None[int64](), t0, t0.Add(time.Hour), "", 10)
	if err != nil || len(p.Rows) != 3 {
		t.Fatalf("readonly read %d %v", len(p.Rows), err)
	}
	_, _, err = r.AddSamples(t.Context(), []store.Sample{{TargetID: 1, TS: t0.Add(time.Hour)}})
	mustErrCode(t, err, store.ErrRefused, "readonly")
	if _, err := Open(b.lopts()); err == nil {
		t.Fatal("store started under a readonly opener")
	}
	_ = r.Close()

	e := newLBed(t)
	ro2 := e.lopts()
	ro2.Mode = ModeReadonly
	if _, err := Open(ro2); err == nil {
		t.Fatal("readonly opened a missing file")
	}
	if ents, _ := os.ReadDir(e.pdir); len(ents) != 0 {
		t.Fatal("readonly created a file")
	}
	v := e.lopts()
	v.Mode, v.LiveLayout = ModeVerify, [2]string{e.dir, e.pdir}
	_, err = Open(v)
	mustErrCode(t, err, store.ErrRefused, "verify_live_path")
	if ents, _ := os.ReadDir(e.dir); len(ents) != 0 {
		t.Fatal("verify touched the live folder")
	}
}

func itoa(v int64) string { return strconv.FormatInt(v, 10) }

func queryCount(t *testing.T, c *sq.Conn, from string) int64 {
	t.Helper()
	st, _, err := c.Prepare("SELECT count(*) FROM " + from)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	st.Step()
	return st.ColumnInt64(0)
}
