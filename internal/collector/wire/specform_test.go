package wire

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// What the meta-schema of spec/api/collector.json cannot express (V-04), as one function over
// the spec text, and a test that breaks the text in each of those ways and wants the fault
// found. A second code base must re-implement these checks (the spec's own description says so).

// specFaults lists the consistency faults of a spec text.
func specFaults(raw []byte) []string {
	s, err := parseSpec(raw)
	if err != nil {
		return []string{"not readable strictly: " + err.Error()}
	}
	var faults []string
	seen := map[string]bool{}
	once := func(kind, name string) {
		if seen[kind+"\x00"+name] {
			faults = append(faults, fmt.Sprintf("%s %q twice", kind, name))
		}
		seen[kind+"\x00"+name] = true
	}
	for _, l := range s.Limits {
		once("limit", l.Name)
	}
	for _, c := range s.Codes {
		once("code list", c.Name)
	}
	for _, e := range s.Errors {
		once("error code", e.Code)
		once("error text", e.Text)
		if needsEscape(e.Text) {
			faults = append(faults, fmt.Sprintf("error text %q needs a JSON escape", e.Text))
		}
	}
	for _, r := range s.Rules {
		once("rule", r.ID)
	}
	for _, o := range s.Objects {
		once("object", o.Name)
		for _, m := range o.Members {
			once("member of "+o.Name, m.Name)
			faults = append(faults, memberFaults(seen, o.Name, m)...)
		}
	}
	return append(faults, requestFaults(seen, s)...)
}

func needsEscape(text string) bool {
	return strings.ContainsFunc(text, func(r rune) bool { return r < 0x20 || r > 0x7e || r == '"' || r == '\\' })
}

// memberFaults: a text has its byte limit, an integer both bounds, a real its largest value,
// and every name a member points at exists. seen holds the names met so far (limits, code lists
// and the objects before this one; an object may point at a later one, so of is checked by
// requestFaults).
func memberFaults(seen map[string]bool, obj string, m specMember) []string {
	var faults []string
	where := obj + "." + m.Name
	bad := func(format string, args ...any) { faults = append(faults, where+": "+fmt.Sprintf(format, args...)) }
	switch m.Type {
	case "text":
		if m.MaxBytes <= 0 {
			bad("a text without max_bytes")
		}
	case "int":
		if m.Min == nil || m.Max == nil {
			bad("an int without min and max")
		}
	case "real":
		if m.Max == nil {
			bad("a real without max")
		}
	case "code":
		if !seen["code list\x00"+m.Codes] {
			bad("codes %q names no code list", m.Codes)
		}
	case "list":
		if !seen["limit\x00"+m.Rows] {
			bad("rows %q names no limit", m.Rows)
		}
	}
	return faults
}

// requestFaults: every of, body and max_body names an entry.
func requestFaults(seen map[string]bool, s specFile) []string {
	var faults []string
	for _, o := range s.Objects {
		for _, m := range o.Members {
			if (m.Type == "list" || m.Type == "object") && !seen["object\x00"+m.Of] {
				faults = append(faults, fmt.Sprintf("%s.%s: of %q names no object", o.Name, m.Name, m.Of))
			}
		}
	}
	for _, r := range s.Requests {
		if !seen["object\x00"+r.Body] || !seen["limit\x00"+r.MaxBody] {
			faults = append(faults, fmt.Sprintf("request %s: body %q or max_body %q names nothing", r.Path, r.Body, r.MaxBody))
		}
	}
	return faults
}

func TestSpecHasNoFaults(t *testing.T) {
	for _, f := range specFaults(readSpec(t)) {
		t.Error(f)
	}
}

// specBreaks are single changes to the spec text, each a fault the meta-schema lets through.
func specBreaks() [][3]string {
	return [][3]string{
		{"an error code twice", `"code": "busy"`, `"code": "storage_full"`},
		{"an error text twice", `"text": "storage full"`, `"text": "busy, try later"`},
		{"a limit name twice", `"name": "member_name"`, `"name": "number_text"`},
		{"a code list twice", `"name": "severity"`, `"name": "status"`},
		{"a member name twice in one object", `"name": "server_host"`, `"name": "server_name"`},
		{"an object name twice", `"name": "ping_hour"`, `"name": "speed_row"`},
		{"a rule id twice", `"id": "row.event"`, `"id": "row.speed"`},
		{"a text without max_bytes", `"max_bytes": 80,`, ``},
		{"an int without max", `"max": 86400000,`, ``},
		{"an int without min", `"min": 1,`, ``},
		{"of names nothing", `"of": "isp"`, `"of": "nope"`},
		{"rows names nothing", `"rows": "events"`, `"rows": "nope"`},
		{"codes names nothing", `"codes": "severity"`, `"codes": "nope"`},
		{"body names nothing", `"body": "poll"`, `"body": "nope"`},
		{"max_body names nothing", `"max_body": "max_body_poll"`, `"max_body": "nope"`},
		{"an error text that needs an escape", `"text": "busy, try later"`, `"text": "busy, \"try\" later"`},
		{"a stray member at the top", `"format": 1,`, `"format": 1, "extra": 1,`},
		{"a stray member in a member", `"type": "flag"`, `"type": "flag", "extra": 1`},
		{"a stray member in a rule", `"id": "row.event",`, `"id": "row.event", "since": 1,`},
		{"a stray member in an error", `"code": "busy",`, `"code": "busy", "retry": 30,`},
	}
}

// TestSpecFaultsAreFound: each of the breaks is reported, so the check above cannot pass a spec
// file that holds one of them.
func TestSpecFaultsAreFound(t *testing.T) {
	raw := readSpec(t)
	for _, b := range specBreaks() {
		if bytes.Count(raw, []byte(b[1])) == 0 {
			t.Errorf("%s: the spec text has no %s to change", b[0], b[1])
			continue
		}
		broken := bytes.Replace(raw, []byte(b[1]), []byte(b[2]), 1)
		if len(specFaults(broken)) == 0 {
			t.Errorf("%s: not found", b[0])
		}
	}
}

// The python flag of every error (V-03 d): the texts the Python server sends are these, read
// from collector/server.py@ad3758c (functions Handler.do_POST, ingest, check_owner).
func TestPythonFlagsOfErrors(t *testing.T) {
	python := map[string]bool{
		"body_too_large": true, "not_an_object": true, "too_many_rows": true, "invalid_box_uid": true,
		"invalid_token": true, "other_token": true,
	}
	for _, e := range loadSpec(t).Errors {
		if e.Python != python[e.Code] {
			t.Errorf("error %s: python %v in the spec", e.Code, e.Python)
		}
		delete(python, e.Code)
	}
	if len(python) != 0 {
		t.Errorf("errors the spec does not have: %v", python)
	}
}

// The request paths, bodies and limits (V-03 d).
func TestRequestsMatchSpec(t *testing.T) {
	want := []specRequest{
		{Path: PathIngest, Method: "POST", Body: "ingest", MaxBody: "max_body_ingest"},
		{Path: PathPoll, Method: "POST", Body: "poll", MaxBody: "max_body_poll"},
	}
	got := loadSpec(t).Requests
	if len(got) != len(want) {
		t.Fatalf("%d requests in the spec", len(got))
	}
	for k := range want {
		if got[k] != want[k] {
			t.Errorf("request %d: spec %+v, code %+v", k, got[k], want[k])
		}
	}
	if PathIngest != "/api/ingest" || PathPoll != "/api/poll" {
		t.Error("the paths of protocol 1 changed")
	}
}
