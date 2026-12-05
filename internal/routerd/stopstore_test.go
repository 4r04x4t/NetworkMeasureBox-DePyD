package routerd

import (
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"nmb/internal/speedstore"
	"nmb/internal/statefile"
	"nmb/internal/testbed/tier"
)

// DIAG-1 round 2 (F3, F4, F5): the stop while a write to the stick holds the speed store, while a
// speed test ignores its cancel, and the order of the marker and the record of the state stopping.

// stopOnTimers sends SIGTERM and moves the bed's clock in 10 ms steps, each only while the stop
// waits on it: while more timers are scheduled than before the signal (the stop's own wait; the
// loop's ticker and the store's stay), so that the stop's time on the daemon's clock is its own.
func stopOnTimers(t *testing.T, b *bed, done <-chan int) int {
	t.Helper()
	p0 := b.clk.Pending()
	b.stopc <- syscall.SIGTERM
	limit := tier.RealDeadline(t, waitLimit).Done()
	for {
		select {
		case code := <-done:
			return code
		case <-limit:
			t.Fatal("the daemon did not stop")
		default:
		}
		if b.clk.Pending() > p0 && settled(b.clk, done) {
			b.clk.Advance(10 * time.Millisecond)
		}
		runtime.Gosched()
	}
}

// stopSettled sends SIGTERM and moves the clock in 50 ms steps, each once the daemon's count of
// timers stayed the same for settleSpins yields (a stop that cancels timers of its own, as the
// runner's does, leaves fewer than before the signal); the stop's time is not judged with it.
func stopSettled(t *testing.T, b *bed, done <-chan int) int {
	t.Helper()
	const settleSpins = 20000
	b.stopc <- syscall.SIGTERM
	limit := tier.RealDeadline(t, waitLimit).Done()
	for {
		prev, same := b.clk.Pending(), 0
		for same < settleSpins {
			select {
			case code := <-done:
				return code
			case <-limit:
				t.Fatal("the daemon did not stop")
			default:
			}
			runtime.Gosched()
			if p := b.clk.Pending(); p != prev {
				prev, same = p, 0
			} else {
				same++
			}
		}
		// Yields alone do not let a goroutine whose thread the OS has not scheduled run (CPU
		// hogs, qemu-user): the engine may not even have seen the cancel yet, and its stop
		// window (engine.Timeout from when it sees it) would start late against the daemon's
		// engineStopBound (gate INT-2c, stop_cut probe). A short real pause gives it its turn:
		// the bed's sanctioned real-time wait, which ends early when a new timer is scheduled
		// and otherwise times out after settlePause (that time-out is the expected case).
		_ = b.clk.BlockUntilPending(prev+1, settlePause)
		if b.clk.Pending() != prev {
			continue
		}
		b.clk.Advance(50 * time.Millisecond)
	}
}

// settlePause is stopSettled's real pause before each step of the clock.
const settlePause = 10 * time.Millisecond

// stopCutOf is the stop line's stop_cut and its time after the marker's stopped_ts.
func stopCutOf(t *testing.T, b *bed) (any, time.Duration) {
	t.Helper()
	stop := lineOf(t, b.lines(), "component_stop")
	at, err := time.Parse(time.RFC3339Nano, stop["time"].(string))
	if err != nil {
		t.Fatal(err)
	}
	run := b.readMarker(runName)
	if run["stop"] != "clean" {
		t.Fatalf("run.json after the stop: %v", run)
	}
	from := time.UnixMilli(int64(run["stopped_ts"].(float64)))
	return values(t, stop)["stop_cut"], at.Sub(from)
}

// DIAG1-R11 (F3), DIAG1-R3 (F4, the store): a write to the stick that hangs holds the store's
// lock; SIGTERM then still ends the daemon within the stop's budget: the record of the state
// stopping does not wait on the store (its snapshot), the store's close is left after its share,
// and the stop line names speed_store. Fails when the record reads the store under its lock, and
// when the stop closes the store without a bound (the daemon never returns).
func TestStopWhileTheStickHangs(t *testing.T) {
	b := speedBed(t, 0, true)
	data := filepath.Join(t.TempDir(), "stick")
	mkdirMode(t, data, 0o700)
	var armed atomic.Bool
	entered, release := make(chan struct{}, 1), make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	b.speed.Stick = func() (*statefile.Dir, error) {
		if armed.Load() {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-release
		}
		return statefile.OpenRoot("DATA", data, statefile.DirRule{UID: b.uid, GID: statefile.AnyGroup, Mode: 0o700})
	}
	stores := make(chan *speedstore.Store, 1)
	b.speed.opened = func(st *speedstore.Store) { stores <- st }
	done := b.start()
	st := <-stores
	armed.Store(true)
	go func() { _, _ = st.Append(speedstore.Row{TS: 1000, Trigger: "manual", Status: "ok", Engine: "iperf3"}) }()
	<-entered // the write holds the store's lock now
	if code := stopOnTimers(t, b, done); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	cut, took := stopCutOf(t, b)
	if cut != cutSpeedStore || took > stopBudget {
		t.Fatalf("stop_cut %v after %v (budget %v)", cut, took, stopBudget)
	}
}

// DIAG1-R3 (F4, the runner): a speed test is cancelled by the stop, and its last row waits on a
// stick that hangs, so the runner's close waits its own StopWait (1.5 s) for the job; the stop
// leaves it after its share and names speed_runner. Fails when the stop calls the runner's Close
// without a bound (no stop_cut speed_runner).
//
// KF-0508: the job the stop left behind then writes nothing to the stick: once the stick answers,
// after the stop has returned, its count and its row are kept in memory and the stick's files are
// as they were at the stop. Fails without stopSpeed's own call of Seal (the store's Close seals
// only once it has the lock, which the hanging count holds): usage.json is then made on the stick
// after the stop; in the gate that write met the removal of the test's folder.
func TestStopWhileASpeedTestHangs(t *testing.T) {
	eng := &stubEngine{block: true, start: make(chan struct{}, 1)}
	b := runBed(t, confOneServer, eng, time.Hour)
	data := filepath.Join(t.TempDir(), "stick")
	mkdirMode(t, data, 0o700)
	var armed atomic.Bool
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	b.speed.Stick = func() (*statefile.Dir, error) {
		if armed.Load() {
			<-release
		}
		return statefile.OpenRoot("DATA", data, statefile.DirRule{UID: b.uid, GID: statefile.AnyGroup, Mode: 0o700})
	}
	stores := make(chan *speedstore.Store, 1)
	b.speed.opened = func(st *speedstore.Store) { stores <- st }
	done := b.start()
	st := <-stores
	if id := askRun(t, b); id != 1 {
		t.Fatalf("job %d", id)
	}
	<-eng.start
	armed.Store(true)
	if code := stopSettled(t, b, done); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	if cut, _ := stopCutOf(t, b); cut != cutSpeedRunner {
		t.Fatalf("stop_cut %v, want %q", cut, cutSpeedRunner)
	}
	atStop := folderText(t, data)
	once.Do(func() { close(release) }) // the stick answers: the job that was left goes on
	b.eventually("the left job's row is in the store", func() bool {
		p, err := st.Rows(0, speedstore.MaxPageRows)
		return err == nil && p.Store == speedstore.PlaceMemory && len(p.Rows) == 1
	})
	if now := folderText(t, data); now != atStop {
		t.Fatalf("the stick was written after the stop:\n%s\nat the stop:\n%s", now, atStop)
	}
}

// folderText is the folder's regular files in name order, each with its size and its content's
// CRC-32.
func folderText(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue // the run folder's socket
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name())) // #nosec G304 -- the test's folder
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&sb, "%s %d bytes crc %08x\n", e.Name(), len(data), crc32.ChecksumIEEE(data))
	}
	return sb.String()
}

// DIAG1-R1 (F5): the record of the state stopping is made after the clean marker is on disk: the
// memory reader, which every record calls, sees run.json clean at its first call after the signal
// (the clock does not move after it, so no tick publishes). Fails when the stop publishes stopping
// before it writes the marker.
func TestStoppingRecordAfterTheMarker(t *testing.T) {
	b := newBed(t)
	var mu sync.Mutex
	var signalled bool
	first := "none"
	d := b.deps()
	d.Memory = func() Memory {
		mu.Lock()
		defer mu.Unlock()
		if signalled && first == "none" {
			data, err := os.ReadFile(filepath.Join(b.dir, runName)) // #nosec G304 -- the test's folder
			first = string(data)
			if err != nil {
				first = "unreadable"
			}
		}
		return fixedMemory()
	}
	done := b.launch(d)
	if err := b.clk.BlockUntilPending(1, waitLimit); err != nil {
		t.Fatal(err)
	}
	b.waitCount(lastStartLine, 1)
	mu.Lock()
	signalled = true
	mu.Unlock()
	if code := b.stop(done, syscall.SIGTERM); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	mu.Lock()
	defer mu.Unlock()
	if !cleanText(first) {
		t.Fatalf("the stopping record was made with run.json %q", first)
	}
}

func cleanText(run string) bool {
	return strings.Contains(run, `"stop":"clean"`)
}
