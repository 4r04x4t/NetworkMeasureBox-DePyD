package wire

import (
	"strings"
	"testing"
)

// The scanner's count of its own work is the measure of the time bound, so it must not lose
// count: every byte stepped over and every name comparison is in it. The lower bounds below
// fail when a part of the scanner stops counting.

// workOf is the work of the validating pass over a body.
func workOf(t *testing.T, body string) int64 {
	t.Helper()
	in := new(Ingest)
	if r := in.Parse([]byte(body), wideOpen()); r != RefNone {
		t.Fatalf("refused (%s): %.80s", r.Code(), body)
	}
	return in.b.sc.work
}

func TestWorkCountsEveryByte(t *testing.T) {
	const n = 10000
	head := `{"box_uid": "` + testUID + `", `
	base := workOf(t, head+`"z": 0}`)
	for _, c := range []struct {
		name, body string
		atLeast    int64
	}{
		{"white space", head + strings.Repeat(" \t\r\n", n/4) + `"z": 0}`, n},
		{"a string of plain bytes", head + `"z": "` + strings.Repeat("a", n) + `"}`, n},
		{"a string of escapes", head + `"z": "` + strings.Repeat(`\n`, n/2) + `"}`, n / 2},
		{"a string of bytes outside ASCII", head + `"z": "` + strings.Repeat("\xc3\xa9", n/2) + `"}`, n / 2},
		{"digits", head + `"z": ` + strings.Repeat("7", n) + `}`, n},
		{"elements", head + `"z": [` + strings.Repeat("0,", n/2) + `0]}`, n / 2},
		{"a member name", head + `"` + strings.Repeat("k", 60) + `": 0, "z": 0}`, 60},
	} {
		if got := workOf(t, c.body) - base; got < c.atLeast {
			t.Errorf("%s: %d more work than the empty case, want at least %d", c.name, got, c.atLeast)
		}
	}
}

// Comparing a name with the unknown names met before it in the same object is counted: 31
// names of 64 bytes that differ in the last byte cost 30*31/2 comparisons of 64 bytes more
// than 31 names of different lengths.
func TestWorkCountsNameComparisons(t *testing.T) {
	const letters, names = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef", maxUnknown - 1 // and "z" is the 32nd name
	same, differ := "", ""
	for k := 0; k < names; k++ {
		same += `"` + strings.Repeat("n", maxNameBytes-1) + letters[k:k+1] + `": 0, `
		differ += `"` + strings.Repeat("n", maxNameBytes-1-k) + letters[k:k+1] + `": 0, ` + strings.Repeat(" ", k)
	}
	head := `{"box_uid": "` + testUID + `", "later": {`
	a := workOf(t, head+same+`"z": 0}}`)
	b := workOf(t, head+differ+`"z": 0}}`)
	compared := int64(names * (names - 1) / 2 * maxNameBytes)
	if a-b < compared*9/10 || a-b > compared*11/10+int64(len(same)) {
		t.Errorf("names of one length cost %d more work than names of different lengths; the comparisons alone are %d bytes", a-b, compared)
	}
}

// knownBodyWork is the work of the validating pass over knownBody, to the unit.
const knownBodyWork = 852

const knownBody = `{"protocol": 1, "box_uid": "` + testUID + `", "box_name": "b", "later": {"a": [1, {"b": null}], "c": "x", "d": 2},
 "speedtests": [{"id": 1, "ts": 5, "server_name": "s", "loss_pct": 0.5, "client_ip": "192.0.2.1", "zz": true}, 7],
 "corrections": [{"cid": 1, "id": 1, "field": "up_loaded_lat_ms", "value": "11.0"}], "share_diagnostics": true,
 "diagnostics": {"ts": 5, "markdown": "report"}}`

// The work of one fixed body, to the unit: a change of what the scanner counts (a count lost
// or added anywhere: bytes, tokens, members, elements, name comparisons) shows here and is
// then made on purpose, with a look at the bound workPerByte in the same change.
func TestWorkOfAKnownBody(t *testing.T) {
	if got := workOf(t, knownBody); got != knownBodyWork {
		t.Errorf("work %d for the fixed body of %d bytes, want %d", got, len(knownBody), knownBodyWork)
	}
}
