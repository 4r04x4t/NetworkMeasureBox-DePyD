package routerd

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nmb/internal/probe/minute"
	"nmb/internal/probe/outage"
	"nmb/internal/statefile"
	tclock "nmb/internal/testbed/clock"
	fakeicmp "nmb/internal/testbed/fakes/icmp"
)

// lookHang are system calls whose opening of the stick's folder waits, once armed, until
// release; closed gets a value when the folder opened by a call that waited is closed again (the
// one write that waited is over then, whatever it did).
type lookHang struct {
	statefile.Ops
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
	closed  chan struct{}
	once    sync.Once
	mu      sync.Mutex
	root    int
}

func newLookHang(t *testing.T) *lookHang {
	t.Helper()
	o := &lookHang{Ops: statefile.SystemOps(), entered: make(chan struct{}, 1), release: make(chan struct{}),
		closed: make(chan struct{}, 4), root: -1}
	t.Cleanup(o.free)
	return o
}

// free lets the call that waits go on; later calls do not wait.
func (o *lookHang) free() {
	o.armed.Store(false)
	o.once.Do(func() { close(o.release) })
}

func (o *lookHang) Open(path string, flags int) (int, error) {
	waited := o.armed.Load()
	if waited {
		select {
		case o.entered <- struct{}{}:
		default:
		}
		<-o.release
	}
	fd, err := o.Ops.Open(path, flags)
	if waited && err == nil {
		o.mu.Lock()
		o.root = fd
		o.mu.Unlock()
	}
	return fd, err
}

func (o *lookHang) Close(fd int) error {
	o.mu.Lock()
	hit := fd == o.root
	if hit {
		o.root = -1
	}
	o.mu.Unlock()
	err := o.Ops.Close(fd)
	if hit {
		o.closed <- struct{}{}
	}
	return err
}

// stick opens dir through these calls, as the profile's mount does.
func (o *lookHang) stick(dir string, uid uint32) func() (*statefile.Dir, error) {
	return func() (*statefile.Dir, error) {
		return statefile.OpenRootWith(o, "DATA", dir, statefile.DirRule{UID: uid, GID: statefile.AnyGroup, Mode: 0o700})
	}
}

// leftWriteEnds stops the daemon, wants the recorder named as cut, lets the stick answer and
// waits until the write that was left is over; it returns the stick's and the run folder's files
// at the stop and after.
func leftWriteEnds(t *testing.T, b *probeBed, o *lookHang, done <-chan int) (atStop, after string) {
	t.Helper()
	if code := stopSettled(t, b.bed, done); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	if cut := values(t, lineOf(t, b.lines(), "component_stop"))["stop_cut"]; cut != cutRecorder {
		t.Fatalf("stop_cut %v, want %q", cut, cutRecorder)
	}
	atStop = folderText(t, b.data) + "run folder:\n" + folderText(t, b.dir)
	o.free()
	select {
	case <-o.closed:
	case <-b.deadline():
		t.Fatal("the write that was left never ended")
	}
	return atStop, folderText(t, b.data) + "run folder:\n" + folderText(t, b.dir)
}

// KF-0509: the recorder's minute waits on a stick that hangs, the stop leaves it after its share
// (stop_cut recorder) and returns; once the stick answers the recorder writes nothing: no minute
// file on the stick, no probe.txt in the run folder. Fails without the recorder's look at the
// seal after its look at the stick (pm-*.txt is then made after the stop), and without the seal
// being set in stopMeasure.
func TestRecorderLeftAtTheStopWritesNothing(t *testing.T) {
	b := newProbeBed(t, func(int, netip.Addr) fakeicmp.Behaviour { return fakeicmp.Behaviour{} })
	o := newLookHang(t)
	b.cfg.Data.Ops = o
	mkdirMode(t, b.data, 0o700)
	o.armed.Store(true)
	done := b.startProbe()
	for entered := false; !entered; {
		select {
		case <-o.entered:
			entered = true
		case <-b.deadline():
			t.Fatal("the recorder never came to the stick")
		default:
			b.advance(500*time.Millisecond, 500*time.Millisecond)
		}
	}
	if atStop, after := leftWriteEnds(t, b, o, done); after != atStop {
		t.Fatalf("written after the stop:\n%s\nat the stop:\n%s", after, atStop)
	}
}

// KF-0509: the same for the outage engine's files: the write of an outage that began waits on
// the stick, the stop leaves the recorder's goroutine, and once the stick answers neither the
// state file nor a list file is written. Fails without sealedStick around the engine's stick
// (open_outages.json is then made after the stop).
func TestOutageWriteLeftAtTheStopWritesNothing(t *testing.T) {
	b := newOutageBed(t, lineNoRoute, true)
	o := newLookHang(t)
	b.cfg.Outage.Stick = o.stick(b.data, b.uid)
	done := b.begin()
	o.armed.Store(true)
	for entered := false; !entered; {
		select {
		case <-o.entered:
			entered = true
		case <-b.deadline():
			t.Fatal("the outage's write never came to the stick")
		default:
			b.run(time.Second)
		}
	}
	atStop, after := leftWriteEnds(t, b.probeBed, o, done)
	if after != atStop {
		t.Fatalf("written after the stop:\n%s\nat the stop:\n%s", after, atStop)
	}
	if _, err := os.Lstat(filepath.Join(b.data, outage.StateName)); !os.IsNotExist(err) {
		t.Fatalf("the state file is on the stick: %v", err)
	}
}

// KF-0509: the stop seals the probe's writes on each of its ways out: the engine did not end in
// its share (stop_cut probe: the recorder's channel stays open and it would go on writing), the
// recorder did not end (stop_cut recorder), and the clean stop. Fails without the seal in
// stopMeasure.
func TestStopMeasureSealsOnEveryPath(t *testing.T) {
	over := make(chan struct{})
	close(over)
	for _, c := range []struct {
		name             string
		engDone, recDone chan struct{}
		cut              string
	}{
		{"probe", make(chan struct{}), make(chan struct{}), cutProbe},
		{"recorder", over, make(chan struct{}), cutRecorder},
		{"clean", over, over, ""},
	} {
		clk := tclock.New(testStart(), nil)
		dm := &daemon{clock: clk}
		dm.measure = &measure{cancel: func() {}, engDone: c.engDone, recDone: c.recDone, results: make(chan minute.Summary)}
		ret := make(chan struct{})
		go func() {
			defer close(ret)
			dm.stopMeasure(clk.Mono().Add(time.Second))
		}()
		if c.cut != "" {
			if err := clk.BlockUntilPending(1, waitLimit); err != nil {
				t.Fatal(err)
			}
			if dm.seal.sealed() {
				t.Fatalf("%s: sealed while the stop still waits for the last write", c.name)
			}
			clk.Advance(time.Second)
		}
		<-ret
		if dm.stopCut != c.cut || !dm.seal.sealed() {
			t.Fatalf("%s: stop_cut %q sealed %v", c.name, dm.stopCut, dm.seal.sealed())
		}
	}
}

// sealAtOpen are system calls that set the seal when the stick's folder is opened: the stop
// comes while the recorder looks at the stick.
type sealAtOpen struct {
	statefile.Ops
	seal *stopSeal
}

func (o sealAtOpen) Open(path string, flags int) (int, error) {
	o.seal.set()
	return o.Ops.Open(path, flags)
}

// KF-0509, the recorder alone: unsealed it writes the minute to the stick and to the run folder;
// sealed while it looks at the stick it writes neither; sealed before, it does not look at the
// stick at all. Fails without each of the recorder's three looks at the seal.
func TestRecorderSealed(t *testing.T) {
	uid := newBed(t).uid
	run, data := filepath.Join(t.TempDir(), "run"), filepath.Join(t.TempDir(), "data")
	mkdirMode(t, run, 0o700)
	mkdirMode(t, data, 0o700)
	rule := statefile.DirRule{UID: uid, GID: statefile.AnyGroup, Mode: 0o700}
	dir, err := statefile.OpenRoot("RUN", run, rule)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	file := statefile.FileRule{UID: uid, GID: statefile.AnyGroup, Mode: 0o600, MaxBytes: 15 << 10}
	seal := &stopSeal{}
	looks := &countOpens{Ops: statefile.SystemOps()}
	place := DataPlace{Path: data, Rule: rule, File: file, Ops: looks}
	r := newRecorder(dir, file, place, []netip.Addr{probeA})
	r.seal = seal
	at := testStart().UnixMilli() / 60_000
	r.write([]minute.Summary{{Minute: at, Target: 0, Sent: 120}})
	first := folderText(t, data) + folderText(t, run)
	if v := r.snapshot(); v.store != storeUSB || first == "" || looks.n.Load() != 1 {
		t.Fatalf("unsealed: view %+v, looks %d, files:\n%s", v, looks.n.Load(), first)
	}
	r.data.Ops = sealAtOpen{Ops: looks, seal: seal} // the stop comes during the look
	r.write([]minute.Summary{{Minute: at + 1, Target: 0, Sent: 120}})
	if now := folderText(t, data) + folderText(t, run); now != first || looks.n.Load() != 2 {
		t.Fatalf("sealed during the look (looks %d): written:\n%s\nbefore:\n%s", looks.n.Load(), now, first)
	}
	r.write([]minute.Summary{{Minute: at + 2, Target: 0, Sent: 120}})
	if now := folderText(t, data) + folderText(t, run); now != first || looks.n.Load() != 2 {
		t.Fatalf("sealed before (looks %d): written:\n%s\nbefore:\n%s", looks.n.Load(), now, first)
	}
}

// countOpens counts the openings of a root folder.
type countOpens struct {
	statefile.Ops
	n atomic.Int64
}

func (o *countOpens) Open(path string, flags int) (int, error) {
	o.n.Add(1)
	return o.Ops.Open(path, flags)
}

// KF-0509: the outage engine's stick behind the seal: open as it is before the seal; after it
// the stick is not asked for; sealed while the look waited, the folder is closed again and not
// given out. No stick stays no stick.
func TestSealedStick(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	mkdirMode(t, data, 0o700)
	uid := newBed(t).uid
	seal := &stopSeal{}
	looks := &countOpens{Ops: statefile.SystemOps()}
	closes := newLookHang(t)
	closes.Ops = looks
	closes.free() // nothing waits: armed below for the bookkeeping of the folder's descriptor only
	closes.armed.Store(true)
	during := false
	open := sealedStick(seal, func() (*statefile.Dir, error) {
		dir, err := closes.stick(data, uid)()
		if during {
			seal.set()
		}
		return dir, err
	})
	if sealedStick(seal, nil) != nil {
		t.Fatal("a stick made of none")
	}
	dir, err := open()
	if err != nil {
		t.Fatalf("before the seal: %v", err)
	}
	_ = dir.Close()
	<-closes.closed
	during = true
	if dir, err := open(); dir != nil || !errors.Is(err, errSealed) {
		t.Fatalf("sealed during the look: %v, %v", dir, err)
	}
	select {
	case <-closes.closed:
	default:
		t.Fatal("the folder opened during the seal was not closed")
	}
	if dir, err := open(); dir != nil || !errors.Is(err, errSealed) || looks.n.Load() != 2 {
		t.Fatalf("after the seal: %v, %v, looks %d", dir, err, looks.n.Load())
	}
}

// KF-0508: the outage engine's own stale temporary file is swept from the stick at the start,
// and the speed store's is left to the store.
func TestOutageTempIsSwept(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	mkdirMode(t, data, 0o700)
	own := "." + outage.StateName + ".4242.0123456789abcdef.tmp"
	other := ".usage.json.4242.0123456789abcdef.tmp"
	for _, n := range []string{own, other} {
		writeFile(t, filepath.Join(data, n), "{half", 0o600)
	}
	o := &lookHang{Ops: statefile.SystemOps(), closed: make(chan struct{}, 4), root: -1}
	sweepOutageTemp(o.stick(data, newBed(t).uid))
	sweepOutageTemp(nil)
	sweepOutageTemp(func() (*statefile.Dir, error) { return nil, errSealed })
	if _, err := os.Lstat(filepath.Join(data, own)); !os.IsNotExist(err) {
		t.Fatalf("the stale temporary file is still there: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(data, other)); err != nil {
		t.Fatalf("the store's temporary file was taken away: %v", err)
	}
}

// KF-0509: the daemon's start sweeps the outage engine's stale temporary file from the stick
// before the engine starts, and leaves the speed store's. Fails without the call of
// sweepOutageTemp in startMeasure.
func TestStartSweepsTheOutageTemp(t *testing.T) {
	b := newOutageBed(t, lineAnswers, true)
	own := "." + outage.StateName + ".4242.0123456789abcdef.tmp"
	other := ".usage.json.4242.0123456789abcdef.tmp"
	for _, n := range []string{own, other} {
		writeFile(t, filepath.Join(b.data, n), "{half", 0o600)
	}
	b.stopOK(b.begin())
	if _, err := os.Lstat(filepath.Join(b.data, own)); !os.IsNotExist(err) {
		t.Fatalf("the stale temporary file is still on the stick: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(b.data, other)); err != nil {
		t.Fatalf("the store's temporary file was taken away: %v", err)
	}
}
