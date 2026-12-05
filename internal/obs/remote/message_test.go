package remote

import (
	"bytes"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	obslog "nmb/internal/obs/log"
)

// T-C03-19 (O-F04-325) and T-C03-64 (e): the RFC 5424 vectors of spec/vectors/log/rfc5424.json.
func TestRFC5424Vectors(t *testing.T) {
	raw, err := os.ReadFile("../../../spec/vectors/log/rfc5424.json") // #nosec G304 -- a vector file
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Vectors []struct {
			ID    string `json:"id"`
			Input struct {
				Kind, Line, Host, Level, Comp, Event string
				PID                                  int
			} `json:"input"`
			Expect struct {
				Output struct {
					Message string `json:"message"`
				} `json:"output"`
			} `json:"expect"`
		} `json:"vectors"`
	}
	if err := json.Unmarshal(raw, &f); err != nil || len(f.Vectors) == 0 {
		t.Fatal(err)
	}
	for _, v := range f.Vectors {
		in := v.Input
		var got []byte
		if in.Kind == "audit" {
			ts, action, err := auditFields([]byte(in.Line))
			if err != nil {
				t.Fatal(err)
			}
			got = AuditMessage([]byte(in.Line), ts, action, in.Host, in.PID)
		} else {
			lvl, _ := obslog.ParseLevel(in.Level)
			got = LogMessage(obslog.RemoteLine{Line: []byte(in.Line + "\n"), Level: lvl, Comp: in.Comp, Event: in.Event,
				Time: []byte(in.Line[9:33]), PID: in.PID}, in.Host)
		}
		if string(got) != v.Expect.Output.Message {
			t.Errorf("%s:\n got %q\nwant %q", v.ID, got, v.Expect.Output.Message)
		}
	}
}

// T-C03-19 (review round 2 finding 7): a datagram is at most 2,048 bytes: a line that fits is
// sent as it is; a longer one without values and stack, then err and msg cut with markers and cut
// set; the result is still one JSON object.
func TestUDPDatagram(t *testing.T) {
	short := line(obslog.LevelInfo, "netd", "small", "fits", 1)
	if d, err := Datagram(short, "box"); err != nil || !bytes.HasSuffix(d, bytes.TrimSuffix(short.Line, []byte("\n"))) {
		t.Fatalf("a line that fits: %q %v", d, err)
	}
	long := `{"time":"2026-11-12T10:00:00.123Z","level":"error","comp":"netd","event":"big","msg":"` + strings.Repeat("m", 1000) +
		`","values":{"a":"` + strings.Repeat("v", 3000) + `"},"err":"` + strings.Repeat("e", 2000) + `","stack":"` + strings.Repeat("s", 4000) +
		`","boot":"0000abcd","mono":1,"pid":1,"seq":9,"cut":5}` + "\n"
	l := obslog.RemoteLine{Line: []byte(long), Level: obslog.LevelError, Comp: "netd", Event: "big", Time: []byte(long[9:33]), PID: 1}
	d, err := Datagram(l, "box")
	if err != nil || len(d) > UDPMax {
		t.Fatalf("%d bytes: %v", len(d), err)
	}
	msg := d[bytes.Index(d, []byte(bom))+len(bom):]
	var m map[string]any
	if err := json.Unmarshal(msg, &m); err != nil {
		t.Fatalf("not one JSON object: %v", err)
	}
	if m["values"] != nil || m["stack"] != nil || !strings.HasSuffix(m["err"].(string), " bytes]") || m["cut"].(float64) < 7000 {
		t.Errorf("datagram line: %v", m)
	}
}

// FuzzRFC5424 (brief 6.2): the message of any line, level, time, host, component, event and pid
// parses with the strict reader of RFC 5424; the header fields are the values made printable, MSG
// is the line byte for byte (after the BOM only when it is UTF-8); a datagram is at most 2,048
// bytes and parses too.
func FuzzRFC5424(f *testing.F) {
	f.Add([]byte(`{"time":"2026-11-12T10:00:00.123Z","level":"info","comp":"netd","event":"e","msg":"m","boot":"00000001","mono":1,"pid":1,"seq":1}`),
		"box", "netd", "e", int8(0), "2026-11-12T10:00:00.123Z", 1)
	f.Add([]byte("\xff{\n"), "", "a b", strings.Repeat("e", 40), int8(-8), "2026-11-12T10:00:00,123Z", -1)
	f.Fuzz(func(t *testing.T, body []byte, host, comp, event string, level int8, ts string, pid int) {
		lvl := obslog.Level(level)
		l := obslog.RemoteLine{Line: body, Level: lvl, Comp: comp, Event: event, Time: []byte(ts), PID: pid}
		p, err := parse5424(LogMessage(l, host))
		if err != nil {
			t.Fatalf("%q does not parse", LogMessage(l, host))
		}
		msg := bytes.TrimSuffix(body, []byte("\n"))
		if p.pri != facilityDaemon*8+lvl.Priority() || p.host != printable(host, hostMax) || p.app != printable(comp, appMax) ||
			p.procID != strconv.Itoa(pid) || p.msgID != printable(event, msgIDMax) || p.ts != stamp(ts) {
			t.Fatalf("header %+v", p)
		}
		if !bytes.Equal(p.msg, msg) || p.hasBOM != utf8.Valid(msg) {
			t.Fatalf("MSG %q (BOM %v) of %q", p.msg, p.hasBOM, body)
		}
		if d, err := Datagram(l, host); err == nil {
			if _, perr := parse5424(d); len(d) > UDPMax || perr != nil {
				t.Fatalf("datagram of %d bytes: %v", len(d), perr)
			}
		}
	})
}

// T-C03-19 (strict RFC 5424): a time not in the library's form is the NILVALUE, a line that is
// not UTF-8 goes without the BOM.
func TestRFC5424Strict(t *testing.T) {
	for ts, want := range map[string]string{"2026-11-12T10:00:00.123Z": "2026-11-12T10:00:00.123Z",
		"2026-11-12T10:00:00,123Z": "-", "2026-11-12t10:00:00.123Z": "-", "2026-11-12T10:00:00.123+01:00": "-",
		"2026-13-12T10:00:00.123Z": "-", "": "-"} {
		l := obslog.RemoteLine{Line: []byte(`{"a":1}`), Level: obslog.LevelInfo, Comp: "netd", Event: "e", Time: []byte(ts)}
		if p, err := parse5424(LogMessage(l, "box")); err != nil || p.ts != want {
			t.Errorf("time %q: %+v %v, want %q", ts, p, err, want)
		}
	}
	l := obslog.RemoteLine{Line: []byte("{\"a\":\"\xff\"}"), Level: obslog.LevelInfo, Comp: "netd", Event: "e"}
	if m := LogMessage(l, "box"); bytes.Contains(m, []byte(bom)) {
		t.Errorf("a line that is not UTF-8 got the BOM: %q", m)
	}
}
