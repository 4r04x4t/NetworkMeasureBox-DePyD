package wire

import (
	"testing"
)

// The on_fail of every member in spec/api/collector.json against what the decoder does (V-03 d):
// each member is given a value that cannot fit it (true; for a flag, the text "true") in an
// otherwise good body, and what happens must be what the spec says: the body refused, the row
// skipped, no consent, the report not stored, or the member NULL.

// rowBase is a row of each kind that is stored as it stands: the members a row needs.
var rowBase = [NumKinds]map[string]string{
	KindSpeed:      {"id": "1"},
	KindPing:       {"hour": "0", "target": `"t"`},
	KindCorrection: {"id": "1", "field": `"error"`},
	KindEvent:      {"id": "1"},
	KindResult:     {"id": "1"},
}

// object writes members as a JSON object, with one of them replaced or added.
func object(base map[string]string, name, value string) string {
	out, sep := "{", ""
	for k, v := range base {
		if k != name {
			out += sep + `"` + k + `": ` + v
			sep = ", "
		}
	}
	return out + sep + `"` + name + `": ` + value + "}"
}

// rowsRead parses a body that holds one list and returns how many rows of the kind are stored.
func rowsRead(t *testing.T, kind int, body string) int {
	t.Helper()
	if kind == KindResult {
		p, r := ParsePoll([]byte(body), Options{Limits: PollLimits(), NowMs: testNow})
		if r != RefNone {
			t.Fatalf("refused (%s): %s", r.Code(), body)
		}
		return p.Stats().Elements[kind] - p.Stats().Skipped[kind]
	}
	in := mustIngest(t, body)
	return in.Stats().Elements[kind] - in.Stats().Skipped[kind]
}

func TestOnFailOfRowMembers(t *testing.T) {
	s := loadSpec(t)
	for kind, names := range rowObjectNames {
		for _, m := range specObjectByName(t, s, names[0]) {
			if want := rowOutcome(t, kind, names[1], m); m.OnFail != want {
				t.Errorf("%s.%s: on_fail %s in the spec, the decoder does %s", names[0], m.Name, m.OnFail, want)
			}
		}
	}
}

// rowOutcome is what the decoder does with a row whose member m holds true (for a boolean
// member: a number), in the words of on_fail.
func rowOutcome(t *testing.T, kind int, list string, m specMember) string {
	t.Helper()
	if m.Type == "raw" {
		return "see_rule"
	}
	bad := "true"
	if m.Type == "bool" {
		bad = "7"
	}
	body := `{"box_uid": "` + testUID + `", "` + list + `": [` + object(rowBase[kind], m.Name, bad) + `]}`
	if rowsRead(t, kind, body) == 0 {
		return "skip_row"
	}
	return "null"
}

func specObjectByName(t *testing.T, s specFile, name string) []specMember {
	t.Helper()
	for _, o := range s.Objects {
		if o.Name == name {
			return o.Members
		}
	}
	t.Fatalf("the spec has no object %s", name)
	return nil
}

// bodyOutcome is what the decoder does with a body object whose member name holds value.
func bodyOutcome(parse func([]byte) (Refusal, bool), base map[string]string, name, value string) string {
	r, consent := parse([]byte(object(base, name, value)))
	switch {
	case r != RefNone:
		return "refuse"
	case consent:
		return "consent"
	}
	return "null"
}

func TestOnFailOfBodyMembers(t *testing.T) {
	s := loadSpec(t)
	base := map[string]string{"box_uid": `"` + testUID + `"`}
	ingest := func(b []byte) (Refusal, bool) {
		in, r := ParseIngest(b, ingestOpts())
		return r, r == RefNone && (in.ShareDiagnostics || in.AllowRemoteControl)
	}
	poll := func(b []byte) (Refusal, bool) {
		p, r := ParsePoll(b, Options{Limits: PollLimits(), NowMs: testNow})
		return r, r == RefNone && p.AllowRemoteControl
	}
	for _, c := range []struct {
		name  string
		parse func([]byte) (Refusal, bool)
	}{{"ingest", ingest}, {"poll", poll}} {
		for _, m := range specObjectByName(t, s, c.name) {
			if want := memberOutcome(c.parse, base, m); m.OnFail != want {
				t.Errorf("%s.%s: on_fail %s in the spec, the decoder does %s", c.name, m.Name, m.OnFail, want)
			}
		}
	}
}

// memberOutcome is what the decoder does with a body whose member m does not fit, in the words
// of on_fail. A flag fits only as true: the text "true" must be no consent.
func memberOutcome(parse func([]byte) (Refusal, bool), base map[string]string, m specMember) string {
	if m.Type != "flag" {
		return bodyOutcome(parse, base, m.Name, "true")
	}
	if bodyOutcome(parse, base, m.Name, "true") != "consent" || bodyOutcome(parse, base, m.Name, `"true"`) != "null" {
		return "true must be consent and the text \"true\" must not"
	}
	return "no_consent"
}

func TestOnFailOfOtherObjects(t *testing.T) {
	s := loadSpec(t)
	for _, m := range specObjectByName(t, s, "isp") {
		in := mustIngest(t, `{"box_uid": "`+testUID+`", "isp": {"`+m.Name+`": true}}`)
		if m.OnFail != "null" || in.Stats().ISP[lookup(ispFields, []byte(m.Name))] != 1 {
			t.Errorf("isp.%s: on_fail %s; a failing value must be NULL and counted", m.Name, m.OnFail)
		}
	}
	good := map[string]string{"ts": "5", "markdown": `"report"`}
	if mustIngest(t, `{"box_uid": "`+testUID+`", "diagnostics": `+object(good, "ts", "5")+`}`).Diagnostics != DiagOK {
		t.Fatal("the good report is not stored")
	}
	for _, m := range specObjectByName(t, s, "diagnostics") {
		in := mustIngest(t, `{"box_uid": "`+testUID+`", "diagnostics": `+object(good, m.Name, "true")+`}`)
		if m.OnFail != "not_stored" || in.Diagnostics == DiagOK {
			t.Errorf("diagnostics.%s: on_fail %s, state %d: a failing value must leave the report out", m.Name, m.OnFail, in.Diagnostics)
		}
	}
}
