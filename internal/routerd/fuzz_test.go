package routerd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"nmb/internal/redact"
	tclock "nmb/internal/testbed/clock"
	"nmb/internal/testbed/reserved"
)

// FuzzDecodeRun: any bytes are a marker of the format with sane members, or absent; never a
// panic. An accepted marker gives one of the two reasons.
func FuzzDecodeRun(f *testing.F) {
	boot := bootOf(1)
	for _, seed := range []string{"", "{}", "null", `{"format":"nmb-run/1","boot":"` + boot + `","pid":7,"started_ts":1,"stopped_ts":2,"stop":"clean"}`,
		`{"format":"nmb-run/1","pid":7,"started_ts":1}`, `{"format":"nmb-run/1","pid":-1,"started_ts":1}`, `{"format":"nmb-run/1","pid":1e99,"started_ts":1}`,
		`{"format":"nmb-run/1","pid":7,"pid":8,"started_ts":1}`, `{"FORMAT":"nmb-run/1","pid":7,"started_ts":1}`, "[1,2", "\xff\xfe"} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		m, ok := decodeRun(data)
		if !ok {
			if m != (runMarker{}) {
				t.Fatalf("a refused marker left values: %+v", m)
			}
			return
		}
		if m.Format != runFormat || m.Pid <= 0 || m.StartedTS <= 0 || (m.Stop != "" && m.Stop != stopClean) || (m.Boot != "" && !validBoot(m.Boot)) {
			t.Fatalf("accepted marker: %+v", m)
		}
		if r := restartReason(m, true, startCounts{}, false, boot); r != reasonClean && r != reasonUnknown {
			t.Fatalf("reason %q", r)
		}
	})
}

// FuzzDecodeStarts: any bytes are counters within their bounds, or absent; the next count
// stays within them too.
func FuzzDecodeStarts(f *testing.F) {
	boot := bootOf(1)
	for _, seed := range []string{"", "{}", `{"format":"nmb-starts/1","boot":"` + boot + `","starts":3,"unclean":1,"pid":7,"started_ts":1}`, `{"format":"nmb-starts/1"}`,
		`{"format":"nmb-starts/1","boot":"` + boot + `","starts":9007199254740991,"unclean":9007199254740990}`,
		`{"format":"nmb-starts/1","starts":0,"unclean":0}`, `{"format":"nmb-starts/1","starts":1,"unclean":-1}`, `{"format":"nmb-starts/1","starts":"1"}`} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		c, ok := decodeStarts(data)
		if !ok {
			if c != (startCounts{}) {
				t.Fatalf("refused counters left values: %+v", c)
			}
			return
		}
		if !saneCounts(c) || !validBoot(c.Boot) || c.Pid < 0 || c.StartedTS < 0 {
			t.Fatalf("accepted counters: %+v", c)
		}
		next, known := nextStarts(c, true, runMarker{}, false, runMarker{Boot: boot, Pid: testPid, StartedTS: 1})
		if !known || !saneCounts(next) || next.Starts < c.Starts && next.Starts != 1 {
			t.Fatalf("next counters %+v after %+v", next, c)
		}
		if _, err := json.Marshal(next); err != nil {
			t.Fatal(err)
		}
	})
}

// saneCounts: at least one start, below 2^53, fewer unclean runs than starts.
func saneCounts(c startCounts) bool {
	return c.Starts >= 1 && c.Starts <= 1<<53-1 && c.Unclean >= 0 && c.Unclean < c.Starts
}

// FuzzLogLine: any texts and any values key give exactly one line: one JSON object, at most
// MaxLineBytes, ended by its newline, without the planted needle and without a raw control
// character.
func FuzzLogLine(f *testing.F) {
	needle := reserved.Token(3)
	scrub, err := redact.BuildScrubber(redact.ProfileLog, redact.Needles{{Key: "run", Value: needle, Kind: redact.KindSecret}})
	if err != nil {
		f.Fatal(err)
	}
	f.Add("component_start", "daemon started", "reason", "unknown", "")
	f.Add("panic", "m", "token", "x?token=abc", "open: token=abc")
	f.Add("e", strings.Repeat("\"\\", 400), "k", strings.Repeat("\xff", 300), "\x00\x1b[2J\n")
	f.Add("\x7f", "0", "0", "0", "0")
	f.Add("ev", "del \x7f csi \u009b[2J", "k", "\x7f\u0085", "\u009f")
	f.Add("ev", "see "+needle, "password", needle, "key="+needle+"\"")
	f.Fuzz(func(t *testing.T, event, msg, key, value, errText string) {
		l, out := testLogger(t, tclock.New(testStart(), nil), scrub)
		l.emit(record{level: levelInfo, event: event, msg: msg, values: []kv{{key, value}, {"n", int64(len(value))}}, err: errText})
		line := []byte(out.String())
		if len(line) == 0 || len(line) > MaxLineBytes || line[len(line)-1] != '\n' || bytes.Count(line, []byte{'\n'}) != 1 {
			t.Fatalf("not one bounded line: %d bytes: %q", len(line), line)
		}
		var obj map[string]any
		if err := json.Unmarshal(line, &obj); err != nil {
			t.Fatalf("not a JSON object: %q: %v", line, err)
		}
		if bytes.Contains(line, []byte(needle)) {
			t.Fatal("the needle is in the line")
		}
		for _, c := range line[:len(line)-1] {
			if c < 0x20 || c == 0x7f {
				t.Fatalf("raw control character in the line: %q", line)
			}
		}
		for _, r := range string(line) {
			if r >= 0x7f && r <= 0x9f {
				t.Fatalf("raw DEL or C1 control character in the line: %q", line)
			}
		}
	})
}
