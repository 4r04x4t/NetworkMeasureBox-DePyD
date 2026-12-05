package auditlog

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/collector/wire"
	"nmb/internal/obs/remote"
	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// fakeRemote records what the chain hands over and answers as told.
type fakeRemote struct {
	mu      sync.Mutex
	seqs    []int64
	lines   [][]byte
	finals  []bool
	refuse  error
	facts   remote.AuditFacts
	deliver bool
}

func (f *fakeRemote) AuditEnqueue(seq int64, line []byte, final bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refuse != nil {
		return f.refuse
	}
	f.seqs, f.lines, f.finals = append(f.seqs, seq), append(f.lines, bytes.Clone(line)), append(f.finals, final)
	return nil
}

func (f *fakeRemote) AuditFacts() remote.AuditFacts {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.facts
}

func (f *fakeRemote) WaitDelivered(ctx context.Context, seq int64) (remote.Delivery, error) {
	if f.deliver {
		return remote.Delivery{Seq: seq}, nil
	}
	return remote.Delivery{}, context.DeadlineExceeded
}

func newClock() *fake.FakeClock {
	return fake.New(time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC), nil)
}

func open(t *testing.T, dir string, r *fakeRemote, seg, keep int64) *Log {
	t.Helper()
	d := Deps{Clock: newClock(), SegmentMax: seg, KeepMax: keep}
	if r != nil {
		d.Remote = func() Remote { return r }
	}
	l, err := Open(dir, d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func entry(action string) Entry {
	return Entry{Actor: "owner", ActorKind: KindPerson, Action: action, Values: map[string]any{"result": "ok"}}
}

func readLines(t *testing.T, path string) [][]byte {
	t.Helper()
	f, err := os.Open(path) // #nosec G304 -- the test's own folder
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out [][]byte
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		out = append(out, bytes.Clone(sc.Bytes()))
	}
	return out
}

// TestChainHashRule: each record carries the F-04c 3.8.2 hash, prev links to the record before,
// seq 1 starts at 64 zeros, and the sink gets the very bytes of the local line.
func TestChainHashRule(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "audit")
	r := &fakeRemote{}
	l := open(t, dir, r, 0, 0)
	for range 3 {
		if w, err := l.Append(entry(ActionCheck), false); err != nil || w.Sent != nil {
			t.Fatal(w, err)
		}
	}
	lines := readLines(t, filepath.Join(dir, "1.jsonl"))
	if len(lines) != 3 {
		t.Fatalf("%d lines", len(lines))
	}
	prev := wire.ZeroHash
	for i, line := range lines {
		var rec record
		if err := json.Unmarshal(line, &rec); err != nil {
			t.Fatal(err)
		}
		if rec.Seq != int64(i+1) || rec.Prev != prev || !wire.AuditHashOK(line, rec.Hash) {
			t.Fatalf("record %d does not link: %s", i, line)
		}
		if !bytes.Equal(r.lines[i], line) || r.seqs[i] != rec.Seq {
			t.Fatalf("sink got other bytes: %s", r.lines[i])
		}
		prev = rec.Hash
	}
}

// TestChainIDMadeOnceAndKept: the id is 32 hex in "chain" (0600); a reopen keeps it and goes on.
func TestChainIDMadeOnceAndKept(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "audit")
	l := open(t, dir, nil, 0, 0)
	id := l.Chain()
	if !wire.ChainIDValid([]byte(id)) {
		t.Fatalf("chain id %q", id)
	}
	fi, err := os.Stat(filepath.Join(dir, chainFile))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("chain file: %v %v", fi, err)
	}
	if _, err := l.Append(entry(ActionCheck), false); err != nil {
		t.Fatal(err)
	}
	_ = l.Close()
	l2 := open(t, dir, nil, 0, 0)
	if l2.Chain() != id || l2.LastSeq() != 1 {
		t.Fatalf("reopen: %s %d", l2.Chain(), l2.LastSeq())
	}
	if w, err := l2.Append(entry(ActionCheck), false); err != nil || w.Seq != 2 {
		t.Fatal(w, err)
	}
}

// TestNewChainOnReinstall: no chain file (a fresh install keeping old files): a new id, seq 1,
// and the old segments kept as old-<n>.jsonl.
func TestNewChainOnReinstall(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "audit")
	l := open(t, dir, nil, 0, 0)
	id := l.Chain()
	_, _ = l.Append(entry(ActionCheck), false)
	_ = l.Close()
	if err := os.Remove(filepath.Join(dir, chainFile)); err != nil {
		t.Fatal(err)
	}
	l2 := open(t, dir, nil, 0, 0)
	if l2.Chain() == id || l2.LastSeq() != 0 {
		t.Fatalf("no new chain: %s %d", l2.Chain(), l2.LastSeq())
	}
	if _, err := os.Stat(filepath.Join(dir, "old-1.jsonl")); err != nil {
		t.Fatal("old segment not kept:", err)
	}
	w, _ := l2.Append(entry(ActionCheck), false)
	var rec record
	_ = json.Unmarshal(readLines(t, filepath.Join(dir, "1.jsonl"))[0], &rec)
	if w.Seq != 1 || rec.Prev != wire.ZeroHash {
		t.Fatalf("new chain does not start at 1: %+v", rec)
	}
}

// TestNewChainWhenUnreadable: a record that no longer links starts a new chain.
func TestNewChainWhenUnreadable(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "audit")
	l := open(t, dir, nil, 0, 0)
	id := l.Chain()
	_, _ = l.Append(entry(ActionCheck), false)
	_, _ = l.Append(entry(ActionCheck), false)
	_ = l.Close()
	seg := filepath.Join(dir, "1.jsonl")
	b, _ := os.ReadFile(seg) // #nosec G304 -- the test's own folder
	broken := bytes.Replace(b, []byte(`"result":"ok"`), []byte(`"result":"no"`), 1)
	if err := os.WriteFile(seg, broken, 0o600); err != nil { // #nosec G703 -- the test's own folder
		t.Fatal(err)
	}
	l2 := open(t, dir, nil, 0, 0)
	if l2.Chain() == id || l2.LastSeq() != 0 {
		t.Fatal("a broken chain was continued")
	}
}

// TestRotateAndDrop: a full segment starts the next with segment_start; past the keep limit the
// oldest is dropped with a check record naming it, and the chain still links.
func TestRotateAndDrop(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "audit")
	l := open(t, dir, nil, 600, 1500)
	for range 20 {
		if _, err := l.Append(entry(ActionCheck), false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "1.jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("oldest segment not dropped")
	}
	segs, _ := l.segments()
	last := readLines(t, filepath.Join(dir, segName(segs[len(segs)-1])))
	all := bytes.Join(readLines(t, filepath.Join(dir, segName(segs[0]))), nil)
	if !bytes.Contains(all, []byte(`"action":"segment_start"`)) || !strings.Contains(string(bytes.Join(last, nil))+string(all), `"dropped":"`) {
		t.Fatal("segment_start or the drop record missing")
	}
	_ = l.Close()
	l2 := open(t, dir, nil, 600, 1500)
	if l2.LastSeq() < 20 {
		t.Fatalf("chain not continued after rotation: %d", l2.LastSeq())
	}
}

func TestEntryRefused(t *testing.T) {
	l := open(t, filepath.Join(t.TempDir(), "audit"), nil, 0, 0)
	for _, e := range []Entry{{Actor: "a", ActorKind: "root", Action: "x"}, {Actor: "", ActorKind: KindBox, Action: "x"},
		{Actor: "a", ActorKind: KindBox, Action: `x"`}, {Actor: "a", ActorKind: KindBox, Action: "x", Values: map[string]any{"hash": ""}}} {
		if _, err := l.Append(e, false); !errors.Is(err, ErrEntry) {
			t.Fatalf("%+v taken: %v", e, err)
		}
	}
	if l.LastSeq() != 0 {
		t.Fatal("a refused record took a seq")
	}
}

// TestModeWaitsForAck: no target refuses with maint_no_remote_target; a check record not
// confirmed refuses with maint_remote_unreachable and writes no maintenance_on; a confirmed one
// starts the mode after the check record.
func TestModeWaitsForAck(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "audit")
	r := &fakeRemote{}
	l := open(t, dir, r, 0, 0)
	var target Confirmer
	m := NewMode(l, func() Confirmer { return target })
	code := func(err error) string {
		var ref *Refused
		if errors.As(err, &ref) {
			return ref.Code
		}
		return ""
	}
	if c := code(m.Start(context.Background(), "owner", KindPerson, nil)); c != CodeNoRemoteTarget {
		t.Fatal(c)
	}
	target = r
	r.facts = remote.AuditFacts{TargetSet: true, Usable: true}
	if c := code(m.Start(context.Background(), "owner", KindPerson, nil)); c != CodeRemoteUnreachable || m.On() {
		t.Fatal(c)
	}
	r.deliver = true
	if err := m.Start(context.Background(), "owner", KindPerson, map[string]any{"until_ts": 1}); err != nil || !m.On() {
		t.Fatal(err)
	}
	got := bytes.Join(r.lines, []byte("\n"))
	if bytes.Count(got, []byte(`"action":"maintenance_on"`)) != 1 || bytes.LastIndex(got, []byte(`"action":"check"`)) > bytes.Index(got, []byte(`maintenance_on`)) {
		t.Fatalf("records: %s", got)
	}
}

// TestModeEndsOnRemoteLost: a refused stream ends the mode with remote_lost as the closing record.
func TestModeEndsOnRemoteLost(t *testing.T) {
	r := &fakeRemote{deliver: true, facts: remote.AuditFacts{TargetSet: true, Usable: true}}
	l := open(t, filepath.Join(t.TempDir(), "audit"), r, 0, 0)
	m := NewMode(l, func() Confirmer { return r })
	if err := m.Start(context.Background(), "owner", KindPerson, nil); err != nil {
		t.Fatal(err)
	}
	r.facts.Lost = true
	if err := m.Watch(); err != nil || m.On() {
		t.Fatal("mode not ended", err)
	}
	n := len(r.lines) - 1
	if !r.finals[n] || !bytes.Contains(r.lines[n], []byte(`"reason":"remote_lost"`)) {
		t.Fatalf("closing record: %s", r.lines[n])
	}
}

// chainReader is a sink that reads the chain id while it takes a record, as remote.Sink does.
type chainReader struct {
	fakeRemote
	l  *Log
	id string
}

func (c *chainReader) AuditEnqueue(seq int64, line []byte, final bool) error {
	c.id = c.l.Chain()
	return c.fakeRemote.AuditEnqueue(seq, line, final)
}

// TestChainReadInsideEnqueue: the sink may read Chain inside Append without a deadlock.
func TestChainReadInsideEnqueue(t *testing.T) {
	c := &chainReader{}
	l, err := Open(filepath.Join(t.TempDir(), "audit"), Deps{Clock: newClock(), Remote: func() Remote { return c }})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	c.l = l
	done := make(chan struct{})
	go func() {
		_, _ = l.Append(entry(ActionCheck), false)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Append blocked on Chain")
	}
	if c.id != l.Chain() {
		t.Fatalf("chain %q", c.id)
	}
}
