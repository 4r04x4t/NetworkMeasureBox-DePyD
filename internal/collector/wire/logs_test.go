package wire

import (
	"bytes"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// The log and audit intake at decode level (brief S-13 7.1, 7.2; T-COL-70, -75): the contract
// file, every refusal of 7.1 that a body alone decides, lines kept byte for byte, the hash rule,
// and the fuzz target of the body scanner.

const logsSpecPath = "../../../spec/api/collector-logs.json"

type logsSpec struct {
	Limits      []specLimit  `json:"limits"`
	Members     []logsMember `json:"members"`
	LineMembers []logsMember `json:"line_members"`
	Answers     []specAnswer `json:"answers"`
}

type logsMember struct {
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	Min      *int64   `json:"min"`
	Max      *int64   `json:"max"`
	MaxBytes int      `json:"max_bytes"`
	Codes    []string `json:"codes"`
}

func TestLogsMatchSpec(t *testing.T) {
	raw, err := os.ReadFile(logsSpecPath)
	if err != nil {
		t.Fatal(err)
	}
	var s logsSpec
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{"max_body_logs": MaxLogsBody, "lines": MaxLogLines, "log_line": MaxLogLine, "chain_id": ChainIDLen,
		"audit_chains": 8, "audit_conflicts": 1000, "audit_records": 100_000}
	if len(s.Limits) != len(want) {
		t.Errorf("%d limits in the spec", len(s.Limits))
	}
	for _, l := range s.Limits {
		if want[l.Name] != l.Value {
			t.Errorf("limit %s: spec %d, code %d", l.Name, l.Value, want[l.Name])
		}
	}
	checkLogMembers(t, s.Members, logsFields(), map[string]string{"lines": "list_of_text", "box_uid": "box_uid", "share_diagnostics": "flag"})
	checkLogMembers(t, s.LineMembers, lineFields(), nil)
	got := map[string]string{"acked": string(AppendLogsAck(nil, 41, 3)),
		"gap": string(AppendRefusalAcked(nil, RefSequenceGap, 38)), "conflict": string(AppendRefusalAcked(nil, RefAuditConflict, 38))}
	for _, a := range s.Answers {
		if got[a.Name] != a.Body {
			t.Errorf("answer %s: got %s, spec %s", a.Name, got[a.Name], a.Body)
		}
	}
}

func checkLogMembers(t *testing.T, ms []logsMember, tab []field, special map[string]string) {
	t.Helper()
	if len(ms) != len(tab) {
		t.Fatalf("%d members in the spec, %d in the code", len(ms), len(tab))
	}
	for k, m := range ms {
		f := tab[k]
		if f.name != m.Name {
			t.Errorf("member %d: spec %s, code %s", k, m.Name, f.name)
			continue
		}
		if typ, ok := special[m.Name]; ok {
			if m.Type != typ {
				t.Errorf("%s: type %s", m.Name, m.Type)
			}
			continue
		}
		checkLogMember(t, f, m)
	}
}

func checkLogMember(t *testing.T, f field, m logsMember) {
	t.Helper()
	switch f.typ {
	case tInt:
		if m.Type != "int" || m.Min == nil || m.Max == nil || *m.Min != f.min || *m.Max != f.max {
			t.Errorf("%s: spec %+v, code %d..%d", m.Name, m, f.min, f.max)
		}
	case tText: // the code reads one byte more, so a value one too long is refused, not cut
		if m.Type != "text" || m.MaxBytes+1 != f.limit && m.MaxBytes != f.limit {
			t.Errorf("%s: spec %d bytes, code %d", m.Name, m.MaxBytes, f.limit)
		}
	case tCode:
		if m.Type != "code" || strings.Join(m.Codes, ",") != strings.Join(f.codes, ",") {
			t.Errorf("%s: codes %v", m.Name, m.Codes)
		}
	}
}

// logsBodyOf builds a body; lines are JSON-encoded strings.
func logsBodyOf(t testing.TB, kind, chain string, first int64, share bool, lines ...string) []byte {
	t.Helper()
	m := map[string]any{"protocol": 1, "box_uid": testUID, "share_diagnostics": share, "kind": kind, "first_seq": first, "lines": lines}
	if chain != "" {
		m["chain"] = chain
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

const testChain = "00112233445566778899aabbccddeeff"

// auditRecord is a sealed record of seq after prev.
func auditRecord(t testing.TB, seq int64, prev string) (string, string) {
	t.Helper()
	line := `{"seq":` + strconv.FormatInt(seq, 10) + `,"ts":1800000000000,"boot":"0a0b0c0d","actor":"box","actor_kind":"box",` +
		`"action":"check","values":{"result":"ok"},"prev":"` + prev + `","hash":""}`
	sealed, ok := SealAudit([]byte(line))
	if !ok {
		t.Fatal("not sealed")
	}
	var m struct{ Hash string }
	_ = json.Unmarshal(sealed, &m)
	return string(sealed), m.Hash
}

// T-COL-70 (decode): every refusal of 7.1 a body decides.
func TestLogsRefusals(t *testing.T) {
	rec1, _ := auditRecord(t, 1, ZeroHash)
	logLine := `{"time":"2026-12-05T10:00:00.000Z","level":"info","comp":"probe","event":"x"}`
	long := `{"m":"` + strings.Repeat("a", MaxLogLine) + `"}`
	many := make([]string, MaxLogLines+1)
	for i := range many {
		many[i] = logLine
	}
	cases := []struct {
		name string
		body []byte
		want Refusal
	}{
		{"empty", nil, RefEmptyBody},
		{"too large", bytes.Repeat([]byte(" "), MaxLogsBody+1), RefBodyTooLarge},
		{"not utf-8", []byte("{\"a\":\"\xff\"}"), RefInvalidJSON},
		{"no json", []byte("{x"), RefInvalidJSON},
		{"an array", []byte("[1]"), RefNotObject},
		{"duplicate", []byte(`{"kind":"log","kind":"log"}`), RefDuplicate},
		{"no protocol", []byte(`{"box_uid":"` + testUID + `"}`), RefProtocol},
		{"protocol 2", bytes.Replace(logsBodyOf(t, "log", "", 1, true, logLine), []byte(`"protocol":1`), []byte(`"protocol":2`), 1), RefProtocol},
		{"bad uid", bytes.Replace(logsBodyOf(t, "log", "", 1, true, logLine), []byte(testUID), []byte("nmb-/../../x"), 1), RefBoxUID},
		{"unknown kind", logsBodyOf(t, "debug", "", 1, true, logLine), RefShape},
		{"no lines", logsBodyOf(t, "log", "", 1, true), RefShape},
		{"lines not a list", []byte(`{"protocol":1,"box_uid":"` + testUID + `","kind":"log","first_seq":1,"lines":"x"}`), RefShape},
		{"a line not a string", []byte(`{"protocol":1,"box_uid":"` + testUID + `","kind":"log","first_seq":1,"lines":[{}]}`), RefShape},
		{"first_seq 0", logsBodyOf(t, "log", "", 0, true, logLine), RefShape},
		{"too many lines", logsBodyOf(t, "log", "", 1, true, many...), RefTooManyRows},
		{"line too long", logsBodyOf(t, "log", "", 1, true, long), RefBadLine},
		{"line not an object", logsBodyOf(t, "log", "", 1, true, `[1]`), RefBadLine},
		{"line with text after", logsBodyOf(t, "log", "", 1, true, `{} {}`), RefBadLine},
		{"line with a newline", logsBodyOf(t, "log", "", 1, true, "{\n}"), RefBadLine},
		{"line duplicate member", logsBodyOf(t, "log", "", 1, true, `{"a":1,"a":2}`), RefBadLine},
		{"empty line", logsBodyOf(t, "log", "", 1, true, ``), RefBadLine},
		{"audit without chain", logsBodyOf(t, "audit", "", 1, true, rec1), RefShape},
		{"audit chain upper case", logsBodyOf(t, "audit", strings.ToUpper(testChain), 1, true, rec1), RefShape},
		{"audit seq out of place", logsBodyOf(t, "audit", testChain, 2, true, rec1), RefBadLine},
		{"audit without hash", logsBodyOf(t, "audit", testChain, 1, true, `{"seq":1,"prev":"`+ZeroHash+`"}`), RefBadLine},
		{"not shared", logsBodyOf(t, "log", "", 1, false, logLine), RefNotShared},
	}
	for _, c := range cases {
		if _, got := ParseLogs(c.body); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got.Code(), c.want.Code())
		}
	}
}

// T-COL-70: a line arrives byte for byte; escapes decode to the bytes the box wrote.
func TestLogsLinesKeepBytes(t *testing.T) {
	lines := []string{`{"msg":"a \"quoted\" <tag> & ü 中","level":"warn","comp":"web"}`, `{"seq":5,"x":[1,{"y":null}]}`}
	l, ref := ParseLogs(logsBodyOf(t, "log", "", 7, true, lines...))
	if ref != RefNone {
		t.Fatal(ref.Code())
	}
	for i, want := range lines {
		if string(l.Line(i)) != want {
			t.Errorf("line %d: %q", i, l.Line(i))
		}
	}
	if m := l.Meta(0); m.Level != "warn" || m.Comp != "web" || l.LastSeq() != 8 || l.Kind != LogKindLog {
		t.Errorf("meta %+v last %d", m, l.LastSeq())
	}
}

func TestAuditHashRule(t *testing.T) {
	rec, hash := auditRecord(t, 1, ZeroHash)
	if !AuditHashOK([]byte(rec), hash) {
		t.Fatal("a sealed record does not verify")
	}
	tampered := strings.Replace(rec, `"result":"ok"`, `"result":"no"`, 1)
	if AuditHashOK([]byte(tampered), hash) {
		t.Error("a changed record verifies")
	}
	twice := strings.Replace(rec, `"values":{`, `"values":{"hash":"`+hash+`",`, 1)
	if AuditHashOK([]byte(twice), hash) {
		t.Error("a record with two hash members verifies")
	}
	if _, ok := SealAudit([]byte(`{"a":1}`)); ok {
		t.Error("sealed a line without a hash member")
	}
	l, ref := ParseLogs(logsBodyOf(t, "audit", testChain, 1, true, rec))
	if ref != RefNone || l.Meta(0).Hash != hash || l.Meta(0).Prev != ZeroHash || l.Chain != testChain {
		t.Fatalf("%s %+v", ref.Code(), l)
	}
}

// FuzzLogsBody: no input makes the decoder panic; an accepted body holds 1..500 lines, each a
// valid UTF-8 one-line JSON object of at most MaxLogLine bytes.
func FuzzLogsBody(f *testing.F) {
	rec, _ := auditRecord(f, 1, ZeroHash)
	seedBodies(f, "logs_decode")
	f.Add(logsBodyOf(f, "audit", testChain, 1, true, rec))
	f.Add(logsBodyOf(f, "log", "", 1, true, `{"a":"\u0000"}`, `{}`))
	f.Add([]byte(`{"protocol":1,"lines":["{\"a\":[[[[[[[[[[1]]]]]]]]]]}"]}`))
	f.Fuzz(func(t *testing.T, body []byte) {
		l, ref := ParseLogs(body)
		if ref != RefNone {
			if l != nil {
				t.Fatal("a refused body gave a decoder")
			}
			return
		}
		if l.Lines() < 1 || l.Lines() > MaxLogLines || !BoxUIDValid([]byte(l.BoxUID)) || !l.Shared {
			t.Fatalf("accepted %+v", l)
		}
		for i := 0; i < l.Lines(); i++ {
			line := l.Line(i)
			if len(line) > MaxLogLine || !utf8.Valid(line) || bytes.ContainsAny(line, "\n\r") || !json.Valid(line) || line[0] != '{' {
				t.Fatalf("line %d accepted: %q", i, line)
			}
		}
	})
}

func TestLogsLineStrictNumbers(t *testing.T) {
	for _, line := range []string{`{"a":NaN}`, `{"a":-Infinity}`, `{"a":[Infinity]}`} {
		if _, ref := ParseLogs(logsBodyOf(t, "log", "", 1, true, line)); ref != RefBadLine {
			t.Errorf("%s: %s", line, ref.Code())
		}
	}
	if _, ref := ParseLogs(logsBodyOf(t, "log", "", 1, true, `{"NaN":"Infinity \"I\""}`)); ref != RefNone {
		t.Errorf("text with N and I refused: %s", ref.Code())
	}
}
