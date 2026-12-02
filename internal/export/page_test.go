package export

import (
	"bytes"
	"context"
	"errors"
	"go/parser"
	"go/token"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// lineSink counts the complete lines it was given; it can fail or announce every write.
type lineSink struct {
	lines   int
	bytes   int
	failAt  int // fail the write that would pass this many bytes (0: never)
	arrived chan struct{}
	release chan struct{}
}

func (s *lineSink) Write(p []byte) (int, error) {
	if s.arrived != nil {
		s.arrived <- struct{}{}
		<-s.release
	}
	if s.failAt > 0 && s.bytes+len(p) > s.failAt {
		return 0, errStalled
	}
	s.lines += bytes.Count(p, []byte("\n"))
	s.bytes += len(p)
	return len(p), nil
}

var errStalled = errors.New("client stopped reading")

// minutePager makes ping minutes on the fly, 5 targets per minute, without keeping them.
type minutePager struct {
	total  int
	served int
	open   bool
	page   []PingMinute
	before func(served int)
	ids    [fakeTargets]int64
	us     [fakeTimes]int64
}

const (
	fakeTargets = 5
	fakeTimes   = 977
)

func (p *minutePager) Next(_ context.Context, after Key, limit int) ([]PingMinute, Key, error) {
	p.open = true
	defer func() { p.open = false }()
	if p.before != nil {
		p.before(p.served)
	}
	for i := range p.ids {
		p.ids[i] = int64(101 + i)
	}
	for i := range p.us {
		p.us[i] = int64(1000 + i)
	}
	p.page = p.page[:0]
	for i := p.served; i < p.total && len(p.page) < limit; i++ {
		us := &p.us[i%fakeTimes]
		p.page = append(p.page, PingMinute{TS: int64(i/fakeTargets) * msPerMinute, TargetID: &p.ids[i%fakeTargets],
			Addr: "192.0.2.1", Label: "GW", Role: "Public DNS", Sent: 120, Lost: int64(i % 3),
			RTTMin: us, RTTAvg: us, RTTP95: us, RTTMax: us, Jitter: us})
	}
	p.served += len(p.page)
	last := after
	if n := len(p.page); n > 0 {
		last = Key{TS: p.page[n-1].TS, ID: *p.page[n-1].TargetID, Valid: true}
	}
	return p.page, last, nil
}

// T-PAGE. REQ-CL-0142, REQ-CL-0151, KF-0111: the export is written page by page. Before every
// read of a page, every row read so far has reached the client (so one page at most is ever
// held), pages are asked with the page size, and a 5,000 row export takes 4 reads.
func TestREQCL0142_KF0111_PageByPage(t *testing.T) {
	sink := &lineSink{}
	p := &minutePager{total: 5000}
	p.before = func(served int) {
		if sink.lines != served+1 {
			t.Errorf("read of the page after row %d began with %d lines at the client, want %d", served, sink.lines, served+1)
		}
	}
	if err := WritePing(context.Background(), sink, p, Options{}); err != nil {
		t.Fatal(err)
	}
	if sink.lines != 5001 {
		t.Errorf("%d lines, want the header and 5000 rows", sink.lines)
	}
	sp := pagerOf(make([]Event, 4500)...)
	if err := WriteEvents(context.Background(), io.Discard, sp); err != nil {
		t.Fatal(err)
	}
	if sp.calls != 4 || sp.limits[0] != PageRows || PageRows != 2000 {
		t.Errorf("%d reads with limit %v, want 4 reads of %d", sp.calls, sp.limits, 2000)
	}
}

// T-PAGE. REQ-CL-0142: while the writer is blocked in a slow client no page read is open, and
// at most one page of rows waits for it (a writer that blocks on a channel; no sleeps).
func TestREQCL0142_NoReadOpenWhileTheClientIsSlow(t *testing.T) {
	sink := &lineSink{arrived: make(chan struct{}), release: make(chan struct{})}
	p := &minutePager{total: 3 * PageRows}
	done := make(chan error, 1)
	go func() { done <- WritePing(context.Background(), sink, p, Options{}) }()
	writes := 0
	for {
		select {
		case <-sink.arrived: // the export goroutine is parked inside Write: its state is at rest
			writes++
			if p.open {
				t.Error("a page read is open while the writer is blocked")
			}
			if waiting := p.served - (sink.lines - 1); waiting > PageRows {
				t.Errorf("%d rows read but not yet written, more than one page", waiting)
			}
			sink.release <- struct{}{}
		case err := <-done:
			if err != nil || writes < 4 || sink.lines != 3*PageRows+1 {
				t.Errorf("err %v, %d writes, %d lines", err, writes, sink.lines)
			}
			return
		}
	}
}

// T-STALL (R-02's side of it; the 60 s timer is S-02's). REQ-CL-0142: when the client is gone
// the export ends with the write error and reads no further page.
func TestREQCL0142_AWriteErrorEndsTheExport(t *testing.T) {
	sink := &lineSink{failAt: 300_000}
	p := &minutePager{total: 50 * PageRows}
	err := WritePing(context.Background(), sink, p, Options{})
	if !errors.Is(err, errStalled) {
		t.Fatalf("err = %v, want the write error", err)
	}
	if p.served > 3*PageRows {
		t.Errorf("%d rows were read after the client was gone", p.served)
	}
}

type errPager struct{ err error }

func (e errPager) Next(context.Context, Key, int) ([]Event, Key, error) { return nil, Key{}, e.err }

type badPager struct {
	rows int
	key  Key
}

func (b badPager) Next(context.Context, Key, int) ([]Event, Key, error) {
	return make([]Event, b.rows), b.key, nil
}

// The source's contract is checked: a read error ends the export with that error; no source,
// more rows than asked, a key that is not valid or does not move end it with ErrPager instead
// of an endless or growing export; a cancelled request reads nothing.
func TestREQCL0142_PagerContract(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("store closed")
	if err := WriteEvents(ctx, io.Discard, errPager{boom}); !errors.Is(err, boom) {
		t.Errorf("read error: %v", err)
	}
	bad := map[string]Pager[Event]{"none": nil, "too many": badPager{rows: PageRows + 1, key: Key{ID: 1, Valid: true}},
		"key not valid": badPager{rows: 1}, "key does not move": badPager{rows: 1, key: Key{ID: 1, Valid: true}}}
	for name, p := range bad {
		if err := WriteEvents(ctx, io.Discard, p); !errors.Is(err, ErrPager) {
			t.Errorf("%s: %v, want ErrPager", name, err)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	sp := pagerOf(Event{ID: 1})
	if err := WriteEvents(cancelled, io.Discard, sp); !errors.Is(err, context.Canceled) || sp.calls != 0 {
		t.Errorf("cancelled: %v after %d reads", err, sp.calls)
	}
}

// An export without rows is the header alone (csv_export.py@7b7b05b:174-176).
func TestREQRE0295_NoRowsGivesTheHeader(t *testing.T) {
	var out bytes.Buffer
	if err := WritePing(context.Background(), &out, pagerOf[PingMinute](), Options{}); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != strings.Join(PingColumns(), ",")+"\r\n" {
		t.Errorf("output %q", got)
	}
}

// memDays is the longest ping export: 120 days of minutes of 5 targets, 864,000 rows.
const memDays = 120

// T-MEM. REQ-CL-0151, KF-0111 (brief 4.6): the heap in use does not grow with the range. It is
// read after a collection at the start of every 16th page; the limit is far under the 80 MB
// the rows would take as one text.
func TestREQCL0151_KF0111_MemoryIsFlatInTheRange(t *testing.T) {
	const limit = 4 << 20
	var base, peak uint64
	pages := 0
	heap := func() uint64 {
		var m runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	p := &minutePager{total: memDays * 24 * 60 * fakeTargets, page: make([]PingMinute, 0, PageRows)}
	p.before = func(int) {
		if pages++; pages%16 != 1 {
			return
		}
		h := heap()
		if base == 0 {
			base = h
		}
		peak = max(peak, h)
	}
	sink := &lineSink{}
	if err := WritePing(context.Background(), sink, p, Options{}); err != nil {
		t.Fatal(err)
	}
	if sink.lines != p.total+1 || pages != p.total/PageRows+1 {
		t.Fatalf("%d lines in %d pages", sink.lines, pages)
	}
	if peak > base+limit {
		t.Errorf("heap grew from %d to %d bytes over %d rows (limit %d)", base, peak, p.total, limit)
	}
	t.Logf("rows %d, bytes %d, heap at start %d, peak %d", p.total, sink.bytes, base, peak)
}

// Brief 4.1: the package is portable format code; it opens no socket, no database and no file.
func TestPackageImportsNoNetNoDatabaseNoFiles(t *testing.T) {
	names, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, e := range names {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), e.Name(), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if path == "os" || path == "unsafe" || path == "syscall" || path == "database/sql" || path == "net" || strings.HasPrefix(path, "net/") || strings.HasPrefix(path, "os/") {
				t.Errorf("%s imports %s", e.Name(), path)
			}
		}
	}
	if checked < 8 {
		t.Errorf("only %d source files checked", checked)
	}
}

// BenchmarkPingPage: formatting one page of 2,000 ping minutes (brief 4.6). The fake source
// reuses its page, so the time is the export's.
func BenchmarkPingPage(b *testing.B) {
	p := &minutePager{total: PageRows, page: make([]PingMinute, 0, PageRows)}
	b.ReportAllocs()
	for range b.N {
		p.served = 0
		if err := WritePing(context.Background(), io.Discard, p, Options{}); err != nil {
			b.Fatal(err)
		}
	}
}

// T-MEM. REQ-CL-0151 (brief 4.6): formatting allocates per page, not per row or cell (a 120 day
// export has 864,000 rows); the fake source reuses its page.
func TestREQCL0151_NoAllocationPerRow(t *testing.T) {
	p := &minutePager{total: PageRows, page: make([]PingMinute, 0, PageRows)}
	allocs := testing.AllocsPerRun(5, func() {
		p.served = 0
		if err := WritePing(context.Background(), io.Discard, p, Options{}); err != nil {
			t.Fatal(err)
		}
	})
	if allocs > PageRows/10 {
		t.Errorf("%v allocations for a page of %d rows", allocs, PageRows)
	}
}
