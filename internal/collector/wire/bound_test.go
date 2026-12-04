package wire

import (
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

// TestWorkIsLinear: the scanner's own count of its work (scanner.work) for parsing a body and
// reading all its rows stays under workPerByte times the body's length plus workFixed, for
// every hostile family at three sizes; and a body 16 times as long costs at most 16 times the
// work and a little. The count does not depend on the machine: this is the time bound without
// a clock. (The benchmark gives the figures in seconds.)
func TestWorkIsLinear(t *testing.T) {
	worst, worstName := 0.0, ""
	families := hostileFamilies()
	for _, v := range vFamilies() { // the verifier's families too
		families = append(families, bodyFamily(v))
	}
	for _, fam := range families {
		if len(fam.build(4<<10)) == 0 {
			continue
		}
		var per [3]float64
		for k, size := range []int{4 << 10, 64 << 10, 1 << 20} {
			data := fam.build(size)
			in := new(Ingest)
			readEveryList(t, in, data, wideOpen())
			work := in.b.sc.work
			if work > workPerByte*int64(len(data))+workFixed {
				t.Errorf("%s, %d bytes: work %d is over the bound", fam.name, len(data), work)
			}
			per[k] = float64(work) / float64(len(data))
			if per[k] > worst {
				worst, worstName = per[k], fam.name
			}
		}
		if per[2] > per[1]*1.05+0.01 {
			t.Errorf("%s: work per byte grows with the body: %.3f at 64 KiB, %.3f at 1 MiB", fam.name, per[1], per[2])
		}
	}
	t.Logf("most work per body byte: %.2f (%s); the bound is %d", worst, worstName, workPerByte)
}

// readEveryList parses a body and reads every row of every list and the report.
func readEveryList(t testing.TB, in *Ingest, data []byte, opt Options) {
	t.Helper()
	if r := in.Parse(data, opt); r != RefNone {
		t.Fatalf("refused: %s", r.Code())
	}
	checkIngest(t, in)
}
