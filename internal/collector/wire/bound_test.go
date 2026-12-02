package wire

import (
	"flag"
	"runtime"
	"testing"
	"unsafe"
)

// The scanner's bounds (spec rules bound.memory and bound.time; REQ-RM-1065):
//
//	allocated bytes for a body of n bytes  <=  fixedAlloc + 3n   (every family)
//	                                        =  one object of fixed size and the box id text,
//	                                           for every body without a long number or address
//	live memory beside the body            <=  fixedAlloc, and the report text when it is read
//	time                                    linear in n
//
// The 3n term is transient: 48 bytes while one number text of 33 to 40 bytes in a real member is
// converted (twice: once in each pass), and such a number takes at least 33 bytes of the body.

const fixedAlloc = 48 << 10

// allocated is the number of bytes and of objects one call of fn allocates (the smallest of
// three tries, so that a background allocation of the runtime does not count).
func allocated(fn func()) (bytes, objects uint64) {
	bytes, objects = ^uint64(0), ^uint64(0)
	for try := 0; try < 3; try++ {
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		fn()
		runtime.ReadMemStats(&after)
		bytes = min(bytes, after.TotalAlloc-before.TotalAlloc)
		objects = min(objects, after.Mallocs-before.Mallocs)
	}
	return bytes, objects
}

func TestAllocationBound(t *testing.T) {
	if size := unsafe.Sizeof(Ingest{}); size > fixedAlloc-64 {
		t.Fatalf("the decoder's fixed state is %d bytes, over the stated bound", size)
	}
	transient := map[string]bool{"long-reals": true}
	for _, fam := range hostileFamilies() {
		for _, size := range []int{4 << 10, 512 << 10} {
			data := fam.build(size)
			rows := 0
			bytes, objects := allocated(func() { rows = readAll(t, data, wideOpen()) })
			if bytes > fixedAlloc+3*uint64(len(data)) {
				t.Errorf("%s, %d bytes: %d bytes allocated, over the bound", fam.name, len(data), bytes)
			}
			if !transient[fam.name] && (objects > 2 || bytes > fixedAlloc) {
				t.Errorf("%s, %d bytes, %d rows: %d bytes in %d objects allocated; want the fixed state and the box id only",
					fam.name, len(data), rows, bytes, objects)
			}
			again := new(Ingest)
			bytes, objects = allocated(func() { readAllInto(t, again, data, wideOpen()) })
			if !transient[fam.name] && (objects > 1 || bytes > 64) {
				t.Errorf("%s, %d bytes: a decoder used again allocated %d bytes in %d objects; want the box id only", fam.name, len(data), bytes, objects)
			}
		}
	}
}

// The poll decoder and the report text keep the same bound.
func TestAllocationBoundPollAndReport(t *testing.T) {
	poll := repeatTo(MaxPollBody, `{"allow_remote_control": true, "box_uid": "`+testUID+`", "results": [`, `{"id": 1, "ok": true, "message": "done\nok"}`, "]}")
	opt := wideOpen()
	bytes, objects := allocated(func() {
		p, r := ParsePoll(poll, opt)
		if r != RefNone {
			t.Fatal(r.Code())
		}
		ri, res := p.Results(), Result{}
		for ri.Next(&res) {
		}
	})
	if objects > 2 || bytes > fixedAlloc {
		t.Errorf("poll: %d bytes in %d objects", bytes, objects)
	}
	report := repeatTo(3<<20, `{"box_uid": "`+testUID+`", "diagnostics": {"ts": 5, "markdown": "`, `line\né`, `"}}`)
	in, r := ParseIngest(report, ingestOpts())
	if r != RefNone {
		t.Fatal(r.Code())
	}
	var md []byte
	bytes, objects = allocated(func() { md = in.Markdown(nil) })
	if objects != 1 || bytes > MaxMarkdown+8192 || len(md) > MaxMarkdown || len(md) < MaxMarkdown-4 {
		t.Errorf("report: %d bytes in %d objects for a text of %d bytes", bytes, objects, len(md))
	}
}

// TestTimeIsLinear: a body 16 times as long takes about 16 times as long, for every family;
// quadratic work would take 256 times as long. The bound is 64 times, wide enough for a busy
// machine and for QEMU. (The benchmark, not this test, gives the figures.)
func TestTimeIsLinear(t *testing.T) {
	const small, factor = 32 << 10, 16
	for _, fam := range hostileFamilies() {
		a, b := fam.build(small), fam.build(small*factor)
		ta, tb := fastest(t, a), fastest(t, b)
		if tb > ta*4*factor {
			t.Errorf("%s: %d bytes take %d ns, %d bytes take %d ns: more than %d times as long", fam.name, len(a), ta, len(b), tb, 4*factor)
		}
	}
}

// fastest is the shorter of two timed runs over data, in ns. Each run is five readings (the
// test sets the benchmark length itself, so that it does not take a second per run).
func fastest(t *testing.T, data []byte) int64 {
	t.Helper()
	length := flag.Lookup("test.benchtime")
	if length == nil {
		t.Fatal("no benchtime flag")
	}
	old := length.Value.String()
	if err := length.Value.Set("5x"); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = length.Value.Set(old) }()
	best := int64(1) << 62
	for try := 0; try < 2; try++ {
		in := new(Ingest)
		res := testing.Benchmark(func(b *testing.B) {
			for b.Loop() {
				readAllInto(b, in, data, wideOpen())
			}
		})
		best = min(best, max(res.NsPerOp(), 1))
	}
	return best
}
