package routerd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"nmb/internal/clock"
	"nmb/internal/redact"
	"nmb/internal/status"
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

// fuzzNeedle is a registered secret of the fuzz scrubber: it must never be in an answer.
const fuzzNeedle = "s3cr3t-fuzz-needle"

// FuzzStatusAnswer (B-R24, brief 6.1): whatever a server answers to status.get, the client
// prints only bounded printable ASCII. The answer is decoded as the client decodes it
// (status.Decode) and judged as fresh, so that everything the server sent is printed, in both
// forms. No registered secret, no byte outside printable ASCII but the line ends, no line
// over its bound, at most the bounded number of lines, the JSON form valid and within its
// bound; an answer that is no record is "unknown, invalid" and nothing else.
func FuzzStatusAnswer(f *testing.F) {
	boot := bootOf(1)
	good := `{"format":"nmb-status/1","component":"nmbd","state":"ok","seq":2,"as_of_ts":1,"as_of_mono":5,"boot":"` + boot +
		`","max_age_ms":15000,"level":"info","last_restart":{"reason":"clean","ts":1},"errors":[],"details":`
	for _, details := range []string{`{}`, `{"profile":"router","pid":7,"ok":true}`, `{"a":"\u001b[2J","b":"x\ny","c":"` + fuzzNeedle + `"}`,
		`{"n":{"m":[1,{"k":null}]},"f":1.5e3,"big":99999999999999999999}`, `{"password":"` + fuzzNeedle + `","A":1,"a":1,"a":2}`,
		`{"k":"` + strings.Repeat("\u009b", 300) + `"}`} {
		f.Add([]byte(good + details + `}`))
	}
	f.Add([]byte(`{}`))
	f.Add([]byte(strings.Replace(good+`{}}`, `"errors":[]`, `"errors":[{"code":"run_write_failed","since_ts":3}]`, 1)))
	f.Add([]byte(strings.Replace(good+`{}}`, `"level":"info"`, `"level":"info","version":"`+fuzzNeedle+`"`, 1)))
	scrub, err := redact.BuildScrubber(redact.ProfileLog, redact.Needles{{Key: "run", Value: fuzzNeedle, Kind: redact.KindSecret}})
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		view := status.View{Reason: status.ReasonInvalid}
		rec, err := status.Decode(data)
		if err == nil {
			view = status.Judge(rec, clock.BootStamp{Boot: rec.Boot, Ms: rec.AsOfMono}, true)
		}
		s := newShown(view, clock.BootStamp{Boot: rec.Boot, Ms: rec.AsOfMono}, err == nil, scrub)
		plain, asJSON := s.bytes(false), s.bytes(true)
		if err != nil && (string(plain) != "daemon: unknown\nreason: invalid\n" || string(asJSON) != `{"known":false,"reason":"invalid"}`+"\n") {
			t.Fatalf("an answer that is no record: %q, %q", plain, asJSON)
		}
		checkAnswerBytes(t, plain, asJSON)
		checkPlainLines(t, string(plain))
		var decoded map[string]any
		if json.Unmarshal(asJSON, &decoded) != nil || len(asJSON) > 32<<10 || decoded["known"] != (err == nil) {
			t.Fatalf("the JSON answer of %d bytes: %q", len(asJSON), asJSON)
		}
	})
}

// checkPlainLines: the plain answer has at most the bounded number of lines, each within its
// bound, and exactly one daemon line, the first.
func checkPlainLines(t *testing.T, plain string) {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(plain, "\n"), "\n")
	// daemon, age_ms, errors, last_restart, the members, details_dropped
	if len(lines) > 4+maxDetailMembers+1 || !strings.HasPrefix(lines[0], "daemon: ") {
		t.Fatalf("%d lines, the first %q", len(lines), lines[0])
	}
	for i, line := range lines {
		// A line is a name of at most 32 bytes and one value; the errors line (the third) a
		// count and at most six codes.
		bound := 32 + 2 + 128
		if i == 2 {
			bound = 8 + 12 + 6*(1+128)
		}
		if len(line) > bound {
			t.Fatalf("line %d has %d bytes: %q", i, len(line), line)
		}
		if i > 0 && strings.HasPrefix(line, "daemon:") {
			t.Fatalf("a second daemon line: %q", line)
		}
	}
}

// checkAnswerBytes: no secret and nothing but printable ASCII and line ends in either form.
func checkAnswerBytes(t *testing.T, forms ...[]byte) {
	t.Helper()
	for _, out := range forms {
		if bytes.Contains(out, []byte(fuzzNeedle)) {
			t.Fatalf("the registered secret is in the answer: %q", out)
		}
		if len(out) == 0 || out[len(out)-1] != '\n' {
			t.Fatalf("the answer does not end its last line: %q", out)
		}
		for i, c := range out {
			if c != '\n' && (c < 0x20 || c > 0x7e) {
				t.Fatalf("byte %#x at %d of the answer %q", c, i, out)
			}
		}
	}
}

// FuzzCleaner (B-R24): the printer's own two readers of the daemon's bytes, without the strict
// decoder in front of them: any text as a value, and any bytes as a details object. A value
// comes out as at most 128 bytes of printable ASCII without the registered secret; of details
// at most maxDetailMembers members come out, each with a member name and a text, a whole number or a truth
// value, and both forms of an answer made of them hold the bounds of FuzzStatusAnswer.
func FuzzCleaner(f *testing.F) {
	for _, seed := range []string{`{}`, `{"a":"b","n":1,"t":true}`, `{"a":{"b":[1]},"c":null,"d":1.5,"a":2}`, `{"k":"` + fuzzNeedle + `"}`,
		`[1,2]`, `{"a":`, "{\"a\":\"\x1b[2J\x9b\"}", `{"` + strings.Repeat("k", 40) + `":1,"B":2,"":3}`, "\xff\xfe{", `"text"`} {
		f.Add("note", []byte(seed))
	}
	f.Add("password", []byte(fuzzNeedle))
	scrub, err := redact.BuildScrubber(redact.ProfileLog, redact.Needles{{Key: "run", Value: fuzzNeedle, Kind: redact.KindSecret}})
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, key string, data []byte) {
		c := cleaner{scrub: scrub}
		text := c.text(key, string(data))
		if len(text) > 128 {
			t.Fatalf("a value of %d bytes", len(text))
		}
		checkAnswerBytes(t, []byte(text+"\n"))
		members, dropped := c.details(data)
		if len(members) > 64 || dropped < 0 {
			t.Fatalf("%d members, %d dropped", len(members), dropped)
		}
		for _, m := range members {
			switch m.v.(type) {
			case string, int64, bool:
			default:
				t.Fatalf("member %q has a value of type %T", m.k, m.v)
			}
			if !validKey(m.k) {
				t.Fatalf("member name %q", m.k)
			}
		}
		s := shown{known: true, rec: c.record(status.Record{Format: status.Format, Component: Component, State: status.StateOK}),
			members: members, dropped: dropped}
		plain, asJSON := s.bytes(false), s.bytes(true)
		checkAnswerBytes(t, plain, asJSON)
		checkPlainLines(t, "daemon: ok\nage_ms: 0\n"+strings.TrimPrefix(string(plain), "daemon: ok\n"))
		if !json.Valid(asJSON) {
			t.Fatalf("the JSON form is not JSON: %q", asJSON)
		}
	})
}
