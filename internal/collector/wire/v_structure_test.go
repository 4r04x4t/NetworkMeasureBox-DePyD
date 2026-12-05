package wire

// Adopted from the independent verifier's tests of S-13a (branch verify/S-13a at 92dff3f), split
// and cleaned for the gate. Duplicates, the limit on unknown names, nesting.

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// duplicateContexts: %s is replaced by the members of one object; every context must refuse a
// duplicate there.
func duplicateContexts() map[string]string {
	return map[string]string{
		"body":                 `{"box_uid": "` + vUID + `", %s}`,
		"isp":                  vBody(`"isp": {%s}`),
		"speed row":            vBody(`"speedtests": [{"id": 1, %s}]`),
		"second speed row":     vBody(`"speedtests": [{"id": 1}, {"id": 2, %s}]`),
		"ping row":             vBody(`"ping_hours": [{"hour": 0, "target": "t", %s}]`),
		"event":                vBody(`"events": [{"id": 1, %s}]`),
		"correction":           vBody(`"corrections": [{"id": 1, "field": "error", %s}]`),
		"diagnostics":          vBody(`"diagnostics": {"ts": 1, "markdown": "m", %s}`),
		"unknown object":       vBody(`"zz": {%s}`),
		"unknown depth 8":      vBody(`"zz": [[[[[[[{%s}]]]]]]]`),
		"unknown obj depth 8":  vBody(`"zz": {"a": {"a": {"a": {"a": {"a": {"a": {"a": {%s}}}}}}}}`),
		"object in list":       vBody(`"speedtests": [[{%s}]]`),
		"object for scalar":    vBody(`"speedtests": [{"id": 1, "server_name": {%s}}]`),
		"object for id":        vBody(`"speedtests": [{"id": {%s}}]`),
		"object for flag":      vBody(`"share_diagnostics": {%s}`),
		"object for box_uid 2": `{"box_uid": {%s}}`,
		"object for list":      vBody(`"speedtests": {%s}`),
		"correction value":     vBody(`"corrections": [{"id": 1, "field": "error", "value": {%s}}]`),
		"correction value arr": vBody(`"corrections": [{"id": 1, "field": "down_bps", "value": [{%s}]}]`),
		"skipped correction":   vBody(`"corrections": [{"id": 0, "field": "nope", "value": {%s}}]`),
		"markdown object":      vBody(`"diagnostics": {"ts": 1, "markdown": {%s}}`),
		"unknown in row":       vBody(`"speedtests": [{"id": 1, "zz": {%s}}]`),
		"unknown in isp":       vBody(`"isp": {"zz": [{%s}]}`),
		"protocol object":      vBody(`"protocol": {%s}`),
		"head text object":     vBody(`"box_name": [{%s}]`),
	}
}

// duplicatePairs are two spellings of one name each, in the spelling of ue.
func duplicatePairs() [][2]string {
	pairs := [][2]string{
		{`"a": 1`, `"a": 2`},
		{`"a": 1`, `"~u0061": 2`},
		{`"~u0061": 1`, `"~u0061": 2`},
		{`"~u00e9": 1`, `"~xc3~xa9": 2`},
		{`"~ud83d~ude00": 1`, `"~xf0~x9f~x98~x80": 2`},
		{`"": 1`, `"": 2`},
		{`"a~/b": 1`, `"a/b": 2`},
		{`"~u0000": 1`, `"~u0000": []`},
		{`"id": 1`, `"~u0069d": 2`},
		{`"value": 1`, `"valu~u0065": 2`},
		{`"ts": 1`, `"t~u0073": {}`},
		{`"name": "a"`, `"n~u0061me": "b"`},
		{`"markdown": "a"`, `"markdow~u006e": "b"`},
	}
	for k := range pairs {
		pairs[k][0], pairs[k][1] = ue(pairs[k][0]), ue(pairs[k][1])
	}
	return pairs
}

func TestVerifyDuplicatesEverywhere(t *testing.T) {
	for name, ctx := range duplicateContexts() {
		for _, p := range duplicatePairs() {
			duplicateRefused(t, name, fmt.Sprintf(ctx, p[0]+", "+p[1]))
			if !strings.Contains(name, "depth 8") { // a filler between the two would nest deeper than the bound
				duplicateRefused(t, name, fmt.Sprintf(ctx, p[0]+`, "between": [1, {"q": 1}], `+p[1]))
			}
		}
		// and the same names apart are accepted (no false duplicate through shared state)
		body := fmt.Sprintf(ctx, ue(`"a": 1, "A": 2, "a ": 3, " a": 4, "~xc3~xa9": 5, "e~xcc~x81": 6`)) // the last two: one letter, composed and not
		if _, code := vIngest(body); code == "duplicate_member" {
			t.Errorf("%s: different names refused as duplicates", name)
		}
	}
}

func duplicateRefused(t *testing.T, name, body string) {
	t.Helper()
	if !json.Valid([]byte(body)) {
		t.Fatalf("%s: the test body is no JSON: %s", name, body)
	}
	if _, code := vIngest(body); code != "duplicate_member" {
		t.Errorf("%s: %q, want duplicate_member\n%s", name, code, body)
	}
}

// The same unknown name in sibling objects of one level, and in parent and child, is no duplicate.
func TestVerifyNoFalseDuplicates(t *testing.T) {
	bodies := []string{
		vBody(`"speedtests": [{"id": 1, "x": 1}, {"id": 2, "x": 1}], "x": 1, "isp": {"x": 1}, "diagnostics": {"x": 1}`),
		vBody(`"x": {"x": {"x": {"x": 1}}, "y": {"x": 1}}, "y": [{"x": 1}, {"x": 2}, [{"x": 3}]]`),
		vBody(`"speedtests": [{"id": 1, "server_name": {"id": 1, "x": 1}, "x": {"id": 2}}, [{"id": 1}], {"id": 2, "x": 2}]`),
		vBody(`"corrections": [{"id": 1, "field": "error", "value": {"id": 1, "field": 2, "value": 3, "x": 1}, "x": 1}], "x": 2`),
		vBody(`"ping_hours": [{"hour": 0, "target": "t", "x": 1}], "events": [{"id": 1, "x": 1}], "corrections": [{"x": 1}]`),
	}
	for _, b := range bodies {
		if _, code := vIngest(b); code != "" {
			t.Errorf("%q for %s", code, b)
		}
	}
}

// ---- the limit of unknown names ---------------------------------------------------------

func unknownMembers(n int, prefix string) string {
	var sb strings.Builder
	for k := 0; k < n; k++ {
		if k > 0 {
			sb.WriteString(", ")
		}
		fmt.Fprintf(&sb, `"%s%d": %d`, prefix, k, k)
	}
	return sb.String()
}

func TestVerifyUnknownNamesLimit(t *testing.T) {
	for _, c := range []struct {
		name, body, want string
	}{
		{"32 in body", vBody(unknownMembers(32, "u")), ""},
		{"33 in body", vBody(unknownMembers(33, "u")), "too_many_unknown_members"},
		{"32 in row", vBody(`"speedtests": [{"id": 1, ` + unknownMembers(32, "u") + `}]`), ""},
		{"33 in row", vBody(`"speedtests": [{"id": 1, ` + unknownMembers(33, "u") + `}]`), "too_many_unknown_members"},
		{"32 in each of two rows", vBody(`"speedtests": [{` + unknownMembers(32, "u") + `}, {` + unknownMembers(32, "w") + `}]`), ""},
		{"33 in skipped object", vBody(`"zz": [{` + unknownMembers(33, "u") + `}]`), "too_many_unknown_members"},
		{"33 in isp", vBody(`"isp": {` + unknownMembers(33, "u") + `}`), "too_many_unknown_members"},
		{"33 in a wrong-typed value", vBody(`"box_name": {` + unknownMembers(33, "u") + `}`), "too_many_unknown_members"},
		{"32 at every level", vBody(unknownMembers(31, "u") + `, "o": {` + unknownMembers(31, "u") + `, "o": {` + unknownMembers(32, "u") + `}}`), ""},
	} {
		if _, code := vIngest(c.body); code != c.want {
			t.Errorf("%s: %q, want %q", c.name, code, c.want)
		}
	}
	// A legitimate newer box: a speed row with all 32 known members and N more that this server does
	// not know yet. 32 more are read; the 33rd refuses the whole upload.
	known := make([]string, 0, len(speedFields))
	for _, f := range speedFields {
		known = append(known, `"`+f.name+`": null`)
	}
	row := func(extra int) string {
		return vBody(`"speedtests": [{"id": 1, ` + strings.Join(known[1:], ", ") + `, ` + unknownMembers(extra, "new_column_") + `}]`)
	}
	if _, code := vIngest(row(32)); code != "" {
		t.Errorf("32 new columns: %q", code)
	}
	if _, code := vIngest(row(33)); code != "too_many_unknown_members" {
		t.Errorf("33 new columns: %q", code)
	}
}

// ---- nesting ----------------------------------------------------------------------------

func TestVerifyNestingBounds(t *testing.T) {
	nest := func(n int, open, close string) string { return strings.Repeat(open, n) + strings.Repeat(close, n) }
	objNest := func(n int) string { return strings.Repeat(`{"a": `, n) + "1" + strings.Repeat("}", n) }
	for _, c := range []struct {
		name, body, want string
	}{
		{"unknown array 8", vBody(`"z": ` + nest(8, "[", "]")), ""},
		{"unknown array 9", vBody(`"z": ` + nest(9, "[", "]")), "nesting_too_deep"},
		{"unknown object 8", vBody(`"z": ` + objNest(8)), ""},
		{"unknown object 9", vBody(`"z": ` + objNest(9)), "nesting_too_deep"},
		{"row unknown 8", vBody(`"speedtests": [{"id": 1, "z": ` + nest(8, "[", "]") + `}]`), ""},
		{"row unknown 9", vBody(`"speedtests": [{"id": 1, "z": ` + objNest(9) + `}]`), "nesting_too_deep"},
		{"row scalar 8", vBody(`"speedtests": [{"id": ` + objNest(8) + `}]`), ""},
		{"row scalar 9", vBody(`"speedtests": [{"id": ` + nest(9, "[", "]") + `}]`), "nesting_too_deep"},
		{"correction value 8", vBody(`"corrections": [{"id": 1, "field": "error", "value": ` + objNest(8) + `}]`), ""},
		{"correction value 9", vBody(`"corrections": [{"id": 1, "field": "error", "value": ` + objNest(9) + `}]`), "nesting_too_deep"},
		{"element 8", vBody(`"speedtests": [` + nest(8, "[", "]") + `]`), ""},
		{"element 9", vBody(`"speedtests": [` + nest(9, "[", "]") + `]`), "nesting_too_deep"},
		{"body array 8", nest(8, "[", "]"), "not_an_object"},
		{"body array 9", nest(9, "[", "]"), "nesting_too_deep"},
		{"100000 open brackets", strings.Repeat("[", 100000), "nesting_too_deep"},
		{"100000 open braces", strings.Repeat(`{"a":`, 100000), "nesting_too_deep"},
		{"100000 open in unknown", vBody(`"z": ` + strings.Repeat("[", 100000)), "nesting_too_deep"},
		{"100000 open in row", `{"speedtests": [{"id": ` + strings.Repeat(`[{"a":`, 100000), "nesting_too_deep"},
	} {
		if _, code := vIngest(c.body); code != c.want {
			t.Errorf("%s: %q, want %q", c.name, code, c.want)
		}
	}
}
