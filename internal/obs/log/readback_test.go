package log

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/statefile"
	fake "nmb/internal/testbed/clock"
)

// Files of RUN/<comp>/ that the library reads back at the next start (level.json, flush.json,
// tail.pending) are untrusted input (brief C-03 7): only what the library itself writes is taken.

func writeRun(t testing.TB, f folders, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.runPath, name), data, fileMode); err != nil {
		t.Fatal(err)
	}
}

func runRuleOf() statefile.FileRule {
	return statefile.FileRule{UID: me(), GID: statefile.AnyGroup, Mode: fileMode, MaxBytes: runFileMax}
}

// T-C03-17 (tail.pending read back): only whole lines of the library reach the tail buffer; a
// damaged line, one with a raw control character, one over 16 KiB and a part line at the end are
// dropped and counted into the next tail_dropped line.
func TestPendingReadBack(t *testing.T) {
	f := compFolders(t, "netd")
	good1 := `{"time":"2026-11-12T10:00:00.000Z","level":"warn","comp":"netd","event":"a","msg":"x` + "\x7f" + `"}`
	good2 := `{"time":"2026-11-12T10:00:01.000Z","level":"warn","comp":"netd","event":"b","msg":""}`
	planted := strings.Join([]string{good1, "not a line", `{"msg":"` + "\x1b[2J" + `"}`,
		`{"msg":"` + strings.Repeat("m", LineMax) + `"}`, good2, `{"part":`}, "\n")
	writeRun(t, f, pendingFile, []byte(planted))
	_, l := tailProc(t, fake.New(testStart, nil), f, CompNetd(), 1)
	l.st.tail.mu.Lock()
	buf, dropped := string(l.st.tail.buf), l.st.tail.dropped
	l.st.tail.mu.Unlock()
	if buf != good1+"\n"+good2+"\n" || dropped != 4 {
		t.Fatalf("taken from tail.pending: %q, %d dropped (want the two lines of the library, 4 dropped)", buf, dropped)
	}
}

// T-C03-05 (level.json read back): a stored window further ahead than 24 h is no file of the
// library: the level stays the configured one and the file is removed; a window of 10 minutes is
// resumed (so the refusal is not the only outcome).
func TestLevelFileReadBack(t *testing.T) {
	clk := fake.New(testStart, nil)
	bs, _ := clk.Boot()
	for _, c := range []struct {
		ahead  time.Duration
		resume bool
	}{{10 * time.Minute, true}, {TTLMax + time.Hour, false}, {1 << 62, false}, {-time.Minute, false}} {
		f := compFolders(t, "netd")
		writeRun(t, f, levelFile, fmt.Appendf(nil, `{"format":%q,"boot":%q,"level":"debug","until_mono":%d,"by":"owner"}`,
			levelFormat, bs.Boot, bs.Ms+c.ahead.Milliseconds()))
		lc := newLevelCtl(clk, LevelInfo, f.run, runRuleOf())
		got := lc.resume()
		lc.close()
		_, err := os.Stat(filepath.Join(f.runPath, levelFile))
		if got != c.resume || !c.resume && (lc.effective() != LevelInfo || !os.IsNotExist(err)) {
			t.Errorf("until_mono %v ahead: resumed %v (want %v), level %s, file %v", c.ahead, got, c.resume, lc.effective(), err)
		}
	}
}

// T-C03-92 (flush.json read back): a stamp after now or below 0 makes the record no record, so a
// planted file cannot hold back the crash flushes of the boot.
func TestFlushFileReadBack(t *testing.T) {
	clk := fake.New(testStart, nil)
	bs, _ := clk.Boot()
	f := compFolders(t, "netd")
	ts := &tailSink{st: &compState{core: &Core{clk: clk}, comp: CompNetd()}, run: f.run, runRule: runRuleOf()}
	for _, c := range []struct {
		last, clean int64
		ok          bool
	}{{bs.Ms - 1000, bs.Ms - 2000, true}, {bs.Ms + 3600_000, bs.Ms, false}, {bs.Ms, bs.Ms + 1, false}, {-1, 0, false}} {
		writeRun(t, f, flushFile, fmt.Appendf(nil, `{"format":%q,"boot":%q,"clean_flush_mono":[%d],"last_flush_mono":%d}`,
			flushFormat, bs.Boot, c.clean, c.last))
		rec, ok := ts.readFlush()
		if ok != c.ok || !ok && !ts.allowed(stopCrash, rec, ok) {
			t.Errorf("last %d clean %d (now %d): record %v, crash flush allowed %v", c.last, c.clean, bs.Ms, ok,
				ts.allowed(stopCrash, rec, ok))
		}
	}
}

// FuzzPendingLines: any bytes of tail.pending: every kept line is a line of the library, in the
// order of the file, and every line of the file is kept or counted.
func FuzzPendingLines(f *testing.F) {
	f.Add([]byte("{\"a\":1}\n{\"b\":\"\x01\"}\nx\n{\"c\":"))
	f.Add([]byte("{}\n\n{\"a\":[1,2]}  \n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		kept, bad := pendingLines(data)
		lines := bytes.Count(data, []byte{'\n'})
		if len(data) > 0 && data[len(data)-1] != '\n' {
			lines++
		}
		rest := data
		for _, l := range bytes.SplitAfter(kept, []byte{'\n'}) {
			if len(l) == 0 {
				continue
			}
			body := l[:len(l)-1]
			if len(l) > LineMax || body[0] != '{' || hasControl(body) || !json.Valid(body) || !bytes.HasSuffix(l, []byte{'\n'}) {
				t.Fatalf("kept %q", l)
			}
			i := bytes.Index(rest, l)
			if i < 0 {
				t.Fatalf("kept %q is not a line of the file in order", l)
			}
			rest = rest[i+len(l):]
			lines--
		}
		if int64(lines) != bad {
			t.Fatalf("%d lines neither kept nor counted (%d counted)", int64(lines)-bad, bad)
		}
	})
}

// FuzzRunFiles: any bytes as level.json or flush.json: a level is resumed only with a valid level,
// actor and an end within 24 h; a flush record only with stamps of this boot not after now.
func FuzzRunFiles(f *testing.F) {
	clk := fake.New(testStart, nil)
	bs, _ := clk.Boot()
	fs := compFolders(f, "netd")
	f.Add(fmt.Appendf(nil, `{"format":%q,"boot":%q,"level":"debug","until_mono":%d,"by":"owner"}`, levelFormat, bs.Boot, bs.Ms+60000), true)
	f.Add(fmt.Appendf(nil, `{"format":%q,"boot":%q,"clean_flush_mono":[%d],"last_flush_mono":%d}`, flushFormat, bs.Boot, bs.Ms, bs.Ms), false)
	ts := &tailSink{st: &compState{core: &Core{clk: clk}, comp: CompNetd()}, run: fs.run, runRule: runRuleOf()}
	f.Fuzz(func(t *testing.T, data []byte, level bool) {
		if level {
			writeRun(t, fs, levelFile, data)
			lc := newLevelCtl(clk, LevelInfo, fs.run, runRuleOf())
			ok := lc.resume()
			s := lc.state()
			rest := s.untilMono.Sub(clk.Mono())
			lc.close()
			if ok && (!s.Level.Valid() || !byOK(s.By) || !s.HasUntil || rest <= 0 || rest > TTLMax) {
				t.Fatalf("resumed %+v from %q", s, data)
			}
			return
		}
		writeRun(t, fs, flushFile, data)
		rec, ok := ts.readFlush()
		_, _ = ts.allowed(stopCrash, rec, ok), ts.allowed(stopClean, rec, ok)
		if ok && !rec.stampsOK(bs.Ms) {
			t.Fatalf("taken %+v from %q", rec, data)
		}
	})
}

// FuzzLevelInput: the level names from outside: log.level's args from another process (decoded
// strictly as the IPC server does) and the configuration's level and remote_level.
func FuzzLevelInput(f *testing.F) {
	f.Add([]byte(`{"level":"debug","ttl_s":600,"by":"maint:0123456789abcdef"}`))
	f.Add([]byte(`{"level":"WARNıNG","by":"owner"}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		var a levelArgs
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if dec.Decode(&a) != nil {
			return
		}
		if lvl, ttl, err := a.check(time.Hour); err == nil {
			if !byOK(a.By) || !lvl.Valid() || ttl%time.Second != 0 || a.TTLS != nil && CheckTTL(lvl, int64(ttl/time.Second)) != nil {
				t.Fatalf("accepted %+v: %s %v", a, lvl, ttl)
			}
		}
		l, note := ParseConfigLevel(a.Level)
		if !l.Valid() || note == ConfigInvalid && l != LevelInfo {
			t.Fatalf("%q gave %s %s", a.Level, l, note)
		}
		if _, ok := upperASCII(strings.Trim(a.Level, " \t")); note != ConfigInvalid && !ok {
			t.Fatalf("%q, not ASCII, was read as %s", a.Level, l)
		}
		if back, n := ParseConfigLevel(l.ConfigName()); back != l || n != ConfigExact {
			t.Fatalf("%s written back reads as %s %s", l, back, n)
		}
	})
}
