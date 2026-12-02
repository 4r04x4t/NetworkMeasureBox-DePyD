package speedconf

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"nmb/internal/statefile"
	"nmb/internal/testbed/tier"
)

// Package RT-WEB-2, fix round 2, finding 3: the daemon's Reader parses root's file and the
// override only when their bytes changed, and never answers with settings that a fresh read of
// the two files would not give.

// encodeMap and parseMap are Encode and Parse by form field, for the tests.
func (t *WebTable) encodeMap(values map[string]string) []byte {
	view := make([]WebValue, len(t.rows))
	for i := range t.rows {
		if v, ok := values[t.rows[i].form]; ok {
			view[i] = WebValue{Field: t.rows[i].form, Value: v, Source: SourceWeb}
		}
	}
	return t.Encode(view)
}

func (t *WebTable) parseMap(raw []byte) (map[string]string, string) {
	vals, set, code := t.Parse(raw)
	if code != "" {
		return nil, code
	}
	out := map[string]string{}
	for i := range t.rows {
		if set>>i&1 != 0 {
			out[t.rows[i].form] = vals[i]
		}
	}
	return out, ""
}

// readerBed is a Reader on root's file in a folder of the test and an override the test sets.
type readerBed struct {
	t     *testing.T
	src   Source
	ov    Overlay
	r     *Reader
	raw   []byte
	err   error
	reads int // how often the override was asked for
}

func newReaderBed(t *testing.T, root string) *readerBed {
	t.Helper()
	b := &readerBed{t: t, src: confDir(t, root), err: missingErr()}
	b.ov = Overlay{Limits: routerLimits(), Read: func() ([]byte, error) { b.reads++; return b.raw, b.err }}
	b.r = NewReader(b.src, b.ov)
	return b
}

func (b *readerBed) override(text string) { b.raw, b.err = []byte(text), nil }

// same fails the test when the Reader's answer is not the one a fresh read of the files gives.
func (b *readerBed) same(what string) Settings {
	b.t.Helper()
	got, want := b.r.Read(), ReadMerged(b.src, b.ov)
	if !reflect.DeepEqual(got, want) {
		b.t.Fatalf("%s: the reader gives\n%+v\na fresh read gives\n%+v", what, got, want)
	}
	return got
}

// fileStat is what a cache by stat would compare (the change time is not in it: it cannot be
// set back, and on a file system that stamps whole seconds it does not move within one).
type fileStat struct {
	dev, ino uint64
	size     int64
	mtime    syscall.Timespec
}

// editInPlace writes text over root's file without a new inode and puts the modification time
// back to what it was; it returns what stat says before and after.
func (b *readerBed) editInPlace(text string) (before, after fileStat) {
	b.t.Helper()
	p := filepath.Join(b.src.Folder, FileName)
	stat := func() fileStat {
		var st syscall.Stat_t
		if err := syscall.Stat(p, &st); err != nil {
			b.t.Fatal(err)
		}
		return fileStat{dev: uint64(st.Dev), ino: uint64(st.Ino), size: st.Size, mtime: st.Mtim} // #nosec G115 -- compared only
	}
	fi, err := os.Stat(p)
	if err != nil {
		b.t.Fatal(err)
	}
	before = stat()
	f, err := os.OpenFile(p, os.O_WRONLY, 0) // #nosec G304 -- the test's own folder
	if err != nil {
		b.t.Fatal(err)
	}
	if _, err = f.WriteString(text); err == nil {
		err = f.Close()
	}
	if err != nil {
		b.t.Fatal(err)
	}
	if err = os.Chtimes(p, fi.ModTime(), fi.ModTime()); err != nil {
		b.t.Fatal(err)
	}
	return before, stat()
}

// TestReaderSeesAnEditThatStatCannot (finding 3: "an edit that keeps the size and happens within
// the same second"): root closes the actions by an edit in place that keeps the inode, the size
// and the modification time. A cache by device, inode, size and mtime would answer with the old
// settings; the Reader compares the bytes, so the very next Read has root's switch.
func TestReaderSeesAnEditThatStatCannot(t *testing.T) {
	const open, closed = webOn + "actions = all\n[iperf]\nduration = 5\n", webOn + "actions = off\n[iperf]\nduration = 7\n"
	b := newReaderBed(t, open)
	b.override("[iperf]\nparallel = 2\n")
	if s := b.same("before the edit"); s.Web.Actions != ActionsAll || s.Iperf.Duration != 5 || s.Override.State != OverrideApplied {
		t.Fatalf("before the edit: %+v %+v", s.Web, s.Override)
	}
	before, after := b.editInPlace(closed)
	if before != after {
		t.Fatalf("the edit shows in dev, inode, size or mtime, so it proves nothing: %+v, %+v", before, after)
	}
	reads := b.reads
	s := b.same("after an edit of the same size, inode and mtime")
	if s.Web.Actions != ActionsOff || s.Iperf.Duration != 7 || s.Override.State != OverrideOff || s.Iperf.Parallel == 2 {
		t.Fatalf("root's switch did not hold at the next read: %+v %+v duration %d", s.Web, s.Override, s.Iperf.Duration)
	}
	if b.reads != reads {
		t.Errorf("the override was read with the actions off")
	}
	b.editInPlace(open)
	if s := b.same("opened again"); s.Web.Actions != ActionsAll || s.Override.State != OverrideApplied || s.Iperf.Parallel != 2 {
		t.Fatalf("after root opened the actions again: %+v %+v", s.Web, s.Override)
	}
}

// TestReaderEqualsAFreshReadAfterEveryChange (finding 3): through every kind of change of the two
// files the Reader's answer is the fresh read's, value for value: values, states, reasons, the
// issues, the lost line and the sum the schedule's settle compares.
func TestReaderEqualsAFreshReadAfterEveryChange(t *testing.T) {
	b := newReaderBed(t, rootConf)
	for _, step := range append(overrideSteps(b), rootSteps(t, b)...) {
		step.do()
		for range 2 {
			if s := b.same(step.name); !step.want(s) {
				t.Fatalf("%s: %+v override %+v state %s %s lost %+v", step.name, s.Iperf, s.Override, s.State, s.Reason, s.Lost)
			}
		}
	}
}

// readerStep is one change of the files and what the settings must say after it.
type readerStep struct {
	name string
	do   func()
	want func(s Settings) bool
}

// overrideSteps are the changes of the override.
func overrideSteps(b *readerBed) []readerStep {
	return []readerStep{
		{"the start", func() {}, func(s Settings) bool { return s.Override.State == OverrideNone && s.Iperf.Duration == 5 }},
		{"nothing changed", func() {}, func(s Settings) bool { return s.Override.State == OverrideNone }},
		{"an override", func() { b.override("[iperf]\nduration = 7\n") }, func(s Settings) bool { return s.Iperf.Duration == 7 && s.Override.Web != 0 }},
		{"the same override", func() {}, func(s Settings) bool { return s.Iperf.Duration == 7 }},
		{"another value", func() { b.override("[iperf]\nduration = 8\n") }, func(s Settings) bool { return s.Iperf.Duration == 8 }},
		{"a damaged override", func() { b.override("[iperf]\nduration = 8\nbogus = 1\n") },
			func(s Settings) bool { return s.Override.State == OverrideRefused && s.Iperf.Duration == 5 }},
		{"an override over the size", func() { b.override("[iperf]\n#" + strings.Repeat("x", MaxOverrideBytes) + "\n") },
			func(s Settings) bool { return s.Override.Code == CodeOversized }},
		{"the stick pulled", func() { b.raw, b.err = nil, ErrNoStick }, func(s Settings) bool { return s.Override.State == OverrideNoStick }},
		{"a refused file on the stick", func() { b.err = &statefile.Error{Op: "read", Reason: statefile.ReasonNotRegular} },
			func(s Settings) bool {
				return s.Override.State == OverrideRefused && s.Override.Code == string(statefile.ReasonNotRegular)
			}},
		{"the override back", func() { b.override("[iperf]\nduration = 9\n") }, func(s Settings) bool { return s.Iperf.Duration == 9 }},
	}
}

// rootSteps are the changes of root's file (the override of the last step before them is applied).
//
//nmb:allow-long one step per kind of change
func rootSteps(t *testing.T, b *readerBed) []readerStep {
	p := filepath.Join(b.src.Folder, FileName)
	write := func(text string, mode os.FileMode) func() { return func() { writeConf(t, b.src.Folder, text, mode) } }
	return []readerStep{
		{"root's value under the override", write(strings.Replace(rootConf, "duration = 5", "duration = 6", 1), 0o644),
			func(s Settings) bool { return s.Iperf.Duration == 9 && s.Override.State == OverrideApplied }},
		{"root sets actions = test", write(rootConf+"[web]\nactions = test\n", 0o644),
			func(s Settings) bool {
				return s.Web.Actions == ActionsTest && s.Override.State == OverrideOff && s.Iperf.Duration == 5
			}},
		{"a bad word", write(rootConf+"[web]\nactions = maybe\n", 0o644), func(s Settings) bool { return s.Web.ActionsBad && s.Web.Actions == ActionsOff }},
		{"the page off", write(strings.Replace(rootConf, "enabled = true", "enabled = false", 1), 0o644), func(s Settings) bool { return !s.Web.Enabled }},
		{"a byte order mark and a long line", write("\xef\xbb\xbf"+rootConf+"#"+strings.Repeat("y", maxLineBytes+10)+"\n[iperf]\nparallel = 3\n", 0o644),
			func(s Settings) bool { return s.Lost != nil && s.Iperf.Parallel == 3 && s.Iperf.Duration == 9 }},
		{"writable by others", write(rootConf, 0o666), func(s Settings) bool { return s.State == StateUnreadable && s.Reason == reasonWritable }},
		{"still writable by others", func() {}, func(s Settings) bool { return s.State == StateUnreadable }},
		{"over the size", write(rootConf+strings.Repeat("#\n", maxFileBytes/2), 0o644),
			func(s Settings) bool {
				return s.State == StateUnreadable && s.Reason == string(statefile.ReasonOversized)
			}},
		{"removed", func() { _ = os.Remove(p) }, func(s Settings) bool { return s.State == StateMissing && s.Sum == 0 }},
		{"still removed", func() {}, func(s Settings) bool { return s.State == StateMissing }},
		{"empty", write("", 0o644), func(s Settings) bool { return s.State == StateOK && !s.Web.Enabled }},
		{"back", write(rootConf, 0o644), func(s Settings) bool { return s.Iperf.Duration == 9 && s.Override.State == OverrideApplied }},
	}
}

// TestReaderParsesOnlyWhatChanged (finding 3, the cost): a Read that finds both files as they
// were allocates a small fraction of what a fresh read of the same files allocates, and a root
// file that changed is parsed with a line buffer of its own size, not the dialect's 64 KiB.
func TestReaderParsesOnlyWhatChanged(t *testing.T) {
	tier.Need(t, tier.Unit)
	if raceEnabled {
		t.Skip("the race detector changes what is allocated")
	}
	b := newReaderBed(t, rootConf)
	b.override("[iperf]\nduration = 7\n")
	b.same("the first read")
	fresh := allocated(func() { ReadMerged(b.src, b.ov) })
	kept := allocated(func() { b.r.Read() })
	n := 0
	changed := allocated(func() {
		n++
		writeConf(t, b.src.Folder, rootConf+"[iperf]\nparallel = "+string(rune('1'+n%4))+"\n", 0o644)
		b.r.Read()
	})
	t.Logf("allocated per read on %s: fresh %d B, the reader with both files unchanged %d B, the reader after a change of root's file %d B",
		runtime.GOARCH, fresh, kept, changed)
	if fresh < maxLineBytes {
		t.Fatalf("a fresh read allocates %d B: the comparison proves nothing", fresh)
	}
	if kept > 2048 {
		t.Errorf("a read of unchanged files allocates %d B", kept)
	}
	if changed >= maxLineBytes {
		t.Errorf("a read after a change of root's file allocates %d B: the 64 KiB line buffer is back", changed)
	}
}

// allocated is the bytes fn allocates per call (the average of some calls, after one to warm up).
func allocated(fn func()) uint64 {
	const runs = 8
	fn()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for range runs {
		fn()
	}
	runtime.ReadMemStats(&after)
	return (after.TotalAlloc - before.TotalAlloc) / runs
}

// TestReaderFileChangesBetweenHashAndParse (finding 3): the parse's line buffer is sized by the
// hash pass; a file that grows a longer line right between the two is parsed again with the
// dialect's own buffer, so no line is reported as too long that is not.
func TestReaderFileChangesBetweenHashAndParse(t *testing.T) {
	b := newReaderBed(t, webOn)
	b.same("the start")
	grown := webOn + "[iperf]\n# " + strings.Repeat("z", 3000) + "\nduration = 7\n"
	writeConf(t, b.src.Folder, webOn+"#\n", 0o644)
	calls := 0
	b.r.between = func() {
		calls++
		writeConf(t, b.src.Folder, grown, 0o644)
	}
	s := b.r.Read()
	b.r.between = nil
	if calls != 1 || s.Lost != nil || len(s.Issues) != 0 || s.Iperf.Duration != 7 {
		t.Fatalf("a file that grew between the hash and the parse (%d): lost %+v issues %+v duration %d", calls, s.Lost, s.Issues, s.Iperf.Duration)
	}
	b.same("after it")
}

// TestReaderIsSafeFromManyGoroutines: the runner's goroutines and the web's read through one
// Reader (run under the race detector by the gate).
func TestReaderIsSafeFromManyGoroutines(t *testing.T) {
	src := confDir(t, rootConf)
	r := NewReader(src, overlayOf("[iperf]\nduration = 7\n"))
	done := make(chan Settings)
	for range 8 {
		go func() {
			var s Settings
			for range 50 {
				s = r.Read()
			}
			done <- s
		}()
	}
	for range 8 {
		if s := <-done; s.Iperf.Duration != 7 || s.Override.State != OverrideApplied {
			t.Fatalf("%+v %+v", s.Iperf, s.Override)
		}
	}
}

// TestKeyRowsAreNeverChanged (fix round 2, finding 2): the schema rows and the key names are
// static data shared by every read (as a literal inside a function they were built by code at
// each read: about 10 KB of the router build's text). No read, parse or check changes a row or
// what it points to.
func TestKeyRowsAreNeverChanged(t *testing.T) {
	snapshot := func() string { return fmt.Sprintf("%#v %#v", keyRows(), knownNames()) }
	before := snapshot()
	b := newReaderBed(t, rootConf+"[iperf]\nauto_direction = download\n[isp]\nconnection_type = fiber\n[data_cap]\nby_type = {\"fiber\": 5}\n")
	for _, override := range []string{"", "[iperf]\nauto_direction = upload\nduration = 7\n", "[iperf]\nbogus = 1\n", "[speedtest]\ndaily_data_limit_mb = 1e3\n"} {
		b.override(override)
		s := b.same(override)
		tb := NewWebTable(routerLimits())
		for _, v := range tb.View(&s) {
			for _, text := range append([]string{v.Value, "x", "0", "true"}, v.Options...) {
				tb.Check(v.Field, text)
			}
			for i := range v.Options {
				v.Options[i] = "changed by a caller" // a view's options are the caller's own
			}
		}
		Read(b.src)
	}
	if after := snapshot(); after != before {
		t.Fatalf("the static key table changed:\n%s\n%s", before, after)
	}
}
