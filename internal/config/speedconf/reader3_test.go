package speedconf

import (
	"errors"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"

	"nmb/internal/testbed/tier"
)

// Package RT-WEB-2, fix round 3: what the Reader's one parse after a change costs, the size in
// its comparison, and answers that are the caller's own.

// TestReaderParseCostsTheLongestLine (R2-4): the one parse after root changed its file does not
// cost more with a larger file, only with a longer line: its line buffer is the file's longest
// line (found by the pass that hashes the file), never the file's size and never the dialect's
// 64 KiB unless root wrote such a line. The figures are logged; brief section 5 has those of
// linux/mips.
func TestReaderParseCostsTheLongestLine(t *testing.T) {
	tier.Need(t, tier.Unit)
	if raceEnabled {
		t.Skip("the race detector changes what is allocated")
	}
	b := newReaderBed(t, rootConf)
	b.same("the first read")
	n := 0
	// after is what the Read after a change of root's file allocates (the average of four; the
	// file is written outside the measurement)
	after := func(tail string) uint64 {
		const runs = 4
		var total uint64
		for range runs {
			n++
			writeConf(t, b.src.Folder, rootConf+"# "+string(rune('a'+n%20))+"\n"+tail, 0o644)
			var before, now runtime.MemStats
			runtime.ReadMemStats(&before)
			b.r.Read()
			runtime.ReadMemStats(&now)
			total += now.TotalAlloc - before.TotalAlloc
		}
		return total / runs
	}
	comment := "# a comment line of a real nmb.conf, about sixty bytes long ....\n"
	const slack = 3072
	small := after("")
	for _, c := range []struct {
		name, tail string
		line       int
	}{
		{"150 comment lines (10 KB)", strings.Repeat(comment, 150), 0},
		{"a file of 64 KiB of short lines", strings.Repeat(comment, maxLineBytes/len(comment)), 0},
		{"a file of 600 KB of short lines", strings.Repeat(comment, 600_000/len(comment)), 0},
		{"one comment line of 4,300 B (longer than any valid value)", "# " + strings.Repeat("z", 4300) + "\n", 4300},
		{"one line of the dialect's limit, 64 KiB", "# " + strings.Repeat("z", maxLineBytes-3) + "\n", maxLineBytes},
		{"one line over the dialect's limit (dropped: it needs no room)", "# " + strings.Repeat("z", 3*maxLineBytes) + "\n", 0},
		{"a line over the limit and one of 2,000 B", "# " + strings.Repeat("z", 3*maxLineBytes) + "\n# " + strings.Repeat("y", 2000) + "\n", 2000},
	} {
		got := after(c.tail)
		t.Logf("%s: the read after root's change allocates %d B on %s (a small file: %d B)", c.name, got, runtime.GOARCH, small)
		// a buffer of the line's length comes from the allocator's next size class: an eighth more at most
		if got > small+uint64(c.line)*9/8+slack { // #nosec G115 -- a small count
			t.Errorf("%s: %d B allocated, want at most the small file's %d B and the line's %d B (and %d B)", c.name, got, small, c.line, slack)
		}
	}
	// the buffer is not too small either: such a file reads as a fresh read does
	writeConf(t, b.src.Folder, rootConf+strings.Repeat(comment, 40)+"[iperf]\nparallel = 3\n# "+strings.Repeat("z", 900)+"\nduration = 8", 0o644)
	if s := b.same("a long line among short ones, no line feed at the end"); s.Lost != nil || s.Iperf.Parallel != 3 || s.Iperf.Duration != 8 {
		t.Errorf("lost %+v parallel %d duration %d", s.Lost, s.Iperf.Parallel, s.Iperf.Duration)
	}
}

// TestReaderComparesTheSize (R2-3): a kept parse is reused only for a file of the same size as
// well as the same sum: with another size noted the file is parsed again.
func TestReaderComparesTheSize(t *testing.T) {
	b := newReaderBed(t, rootConf)
	parses := 0
	b.r.between = func() { parses++ }
	b.same("the first read")
	b.same("the second read")
	if parses != 1 {
		t.Fatalf("%d parses for two reads of one file", parses)
	}
	b.r.size++
	b.same("after the noted size was changed")
	if parses != 2 || b.r.size != len(rootConf) {
		t.Errorf("%d parses, size %d noted (the file has %d B)", parses, b.r.size, len(rootConf))
	}
}

// TestReaderAnswersAreTheCallersOwn (R2-5): whatever a caller does with an answer's slices, map
// and lost line is in no later answer and not in the kept parse.
func TestReaderAnswersAreTheCallersOwn(t *testing.T) {
	text := rootConf + "[iperf]\nbogus = 1\nno delimiter here\n[speedtest]\nmixed_engines = iperf3,ookla\nlibrespeed_servers = https://speed.example/a\n" +
		"[isp]\nconnection_type = fiber\n[data_cap]\nby_type = {\"fiber\": 5}\n"
	b := newReaderBed(t, text)
	b.override("[iperf]\nduration = 7\n")
	first := b.same("the first read")
	for what, n := range map[string]int{"extra servers": len(first.Iperf.ExtraServers), "mixed engines": len(first.Speedtest.MixedEngines),
		"librespeed servers": len(first.Speedtest.LibreSpeed.Servers), "issues": len(first.Issues), "by_type": len(first.DataCap.ByType)} {
		if n == 0 {
			t.Fatalf("the file gives no %s: the test would prove nothing (%+v)", what, first)
		}
	}
	if first.Lost == nil {
		t.Fatal("no lost line")
	}
	for range 2 { // through the kept answer and, after a change of the override, through a new merge
		s := b.r.Read()
		s.Iperf.ExtraServers[0], s.Speedtest.MixedEngines[0], s.Speedtest.LibreSpeed.Servers[0] = "changed", "changed", "changed"
		s.Issues[0].Code, s.Lost.Code = "changed", "changed"
		s.DataCap.ByType["fiber"], s.DataCap.ByType["added"] = 99, 1
		b.same("after a caller changed its answer")
		b.override("[iperf]\nduration = 8\n")
	}
}

// TestScanOfAFilesBytes (R2-3): the pass that hashes root's file gives the state, reason and sum
// a parse of the same bytes gives, the size and the longest line the dialect takes; it ends at a
// file that gives more bytes than a read takes (one that grew after its size was checked at the
// open) and at a read error, with the read's own states, and whatever the buffer's size is.
func TestScanOfAFilesBytes(t *testing.T) {
	sumOf := func(text string) uint64 {
		d := document{sum: fnvOffset}
		d.hash([]byte(text))
		return d.sum
	}
	atLimit := rootConf + strings.Repeat("#", maxFileBytes-len(rootConf))
	lines := "[iperf]\n# " + strings.Repeat("z", 700) + "\nduration = 7\r\nlast line without a line feed"
	for name, c := range map[string]struct {
		text string
		want stamp
	}{
		"empty":               {"", stamp{state: StateOK, sum: fnvOffset}},
		"lines":               {lines, stamp{state: StateOK, sum: sumOf(lines), size: len(lines), line: 703}},
		"exactly the limit":   {atLimit, stamp{state: StateOK, sum: sumOf(atLimit), size: maxFileBytes, line: len("[web]\n") + 8}},
		"one over the limit":  {atLimit + "#", stamp{state: StateUnreadable, reason: "oversized"}},
		"far over the limit":  {atLimit + atLimit, stamp{state: StateUnreadable, reason: "oversized"}},
		"a line at the limit": {strings.Repeat("y", maxLineBytes) + "\nx\n", stamp{state: StateOK, size: maxLineBytes + 3, line: maxLineBytes + 1}},
		"a line over it":      {strings.Repeat("y", maxLineBytes+1) + "\nxy\n", stamp{state: StateOK, size: maxLineBytes + 5, line: 3}},
	} {
		for _, size := range []int{1, 7, 512, 4096} {
			got := scan(strings.NewReader(c.text), make([]byte, size))
			if c.want.state == StateOK && c.want.sum == 0 {
				c.want.sum = sumOf(c.text)
			}
			if name == "exactly the limit" {
				c.want.line = got.line // the longest line of rootConf: only its bound is this test's
			}
			if got != c.want || got.line > maxLineBytes+1 {
				t.Errorf("%s, buffer %d: %+v, want %+v", name, size, got, c.want)
			}
		}
	}
	if got := scan(iotest.ErrReader(errors.New("read failed")), make([]byte, 16)); got != (stamp{state: StateUnreadable, reason: "io"}) {
		t.Errorf("a read error: %+v", got)
	}
	// the pass ends at the limit: a file that never ends is not read on
	endless := &countingReader{}
	if got := scan(endless, make([]byte, 512)); got.state != StateUnreadable || endless.n > maxFileBytes+512 {
		t.Errorf("a file that grows without end: %+v after %d bytes", got, endless.n)
	}
}

// countingReader gives bytes without end and counts them.
type countingReader struct{ n int }

func (c *countingReader) Read(p []byte) (int, error) {
	c.n += len(p)
	return len(p), nil
}
