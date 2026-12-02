package log

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// FuzzLineEncode (brief 6.2): any field values give one valid JSON line of at most 16 KiB whose
// fields keep their limits and decode back to the scrubbed values or their cut form.
func FuzzLineEncode(f *testing.F) {
	f.Add("msg", "err", "key", "value", int64(1), "stack")
	f.Add(strings.Repeat("\"", 3000), strings.Repeat("\x01", 900), "k_9", strings.Repeat("é", 5000), int64(-1<<62), strings.Repeat("s", 9000))
	f.Fuzz(func(t *testing.T, msg, errText, key, value string, n int64, stack string) {
		c := &Core{}
		c.scrub.set(nameScrubber{})
		st := &compState{core: c, comp: CompNetd()}
		p := st.prepareText(LevelError, "dhcp", "fuzz_event", msg, errors.New(errText),
			[]Field{Str(key, value), Int("n", n), Group("g", Str("in", value))})
		p.stack.orig = escapedString(stack)
		p.time, p.boot, p.pid = time.Unix(0, 0), "00000001", 1
		line := p.fit().withSeq(9007199254740991)
		if len(line) > LineMax || !json.Valid(line) {
			t.Fatalf("line of %d bytes, valid %v", len(line), json.Valid(line))
		}
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil || m["event"] != "fuzz_event" || m["seq"] != 9007199254740991.0 {
			t.Fatalf("decoded %v %v", m, err)
		}
		if s, _ := m["msg"].(string); len(escapedString(s)) > MsgMax {
			t.Fatal("msg over its limit")
		}
		// Each byte that starts no valid UTF-8 sequence is one U+FFFD (the rule of a conversion to
		// []rune in the Go specification; strings.ToValidUTF8 would make one of a whole run).
		if string([]rune(msg)) == m["msg"] || strings.Contains(m["msg"].(string), "…[cut ") {
			return
		}
		t.Fatalf("msg %q came back as %q", msg, m["msg"])
	})
}

// FuzzShortenLine: any bytes as the line of a datagram (remote.Datagram): an error or one valid
// JSON object. (Lines of tail.pending read back are checked by pendingLines, FuzzPendingLines.)
func FuzzShortenLine(f *testing.F) {
	f.Add([]byte(`{"time":"2026-11-12T10:00:00.123Z","level":"info","comp":"netd","event":"e","msg":"m","values":{"a":1},"stack":"s","seq":1,"cut":3}`), 200)
	f.Add([]byte(`{"msg":"`+strings.Repeat("\\u0001", 500)+`","err":"x"}`), 100)
	f.Fuzz(func(t *testing.T, line []byte, limit int) {
		limit = max(limit%4096, 0)
		out, err := ShortenLine(line, limit)
		if err != nil {
			return
		}
		if !json.Valid(out) {
			t.Fatalf("%q gave %q", line, out)
		}
	})
}

// FuzzTailArgs: the args of log.tail and log.follow from another process: decoded strictly and
// checked; an accepted filter keeps every bound.
func FuzzTailArgs(f *testing.F) {
	f.Add([]byte(`{"level":"debug","comp":"netd","sub":"dhcp","q":"x","limit":10,"after":{"boot":"0000abcd","pid":1,"seq":2}}`))
	f.Add([]byte(`{"limit":-1}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		var a tailArgs
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		if dec.Decode(&a) != nil {
			return
		}
		fl, err := a.filter()
		if err != nil {
			return
		}
		if len(fl.Q) > QMax || fl.Limit < 0 || fl.Limit > TailLimitMax || fl.After != nil && !bootOK(fl.After.Boot) {
			t.Fatalf("accepted %+v", fl)
		}
	})
}
