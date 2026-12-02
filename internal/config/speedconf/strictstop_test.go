package speedconf

import (
	"bytes"
	"strings"
	"testing"
)

// R3-1: the web's override (strict) is refused at its first continued line and at its first
// dropped line; nothing after it is read and no continued value is joined.
func TestStrictParseStopsAtFirstContinuedOrDroppedLine(t *testing.T) {
	want := map[string]bool{"iperf": true, "speedtest": true}
	cont := "[iperf]\ntarget_port=1\n" + strings.Repeat(" 1\n", 336) + "duration=9\n"
	doc, err := parseWith(bytes.NewReader([]byte(cont)), want, len(cont), true)
	if err != nil || doc.lost == nil || doc.lost.Line != 3 || doc.lost.Code != CodeMultiline {
		t.Fatalf("continued value: lost %+v, err %v; want multiline at line 3", doc.lost, err)
	}
	if e := doc.keys["iperf"]["target_port"]; e == nil || e.value != "1" || e.multiline {
		t.Errorf("the continued value was joined: %+v", e)
	}
	if doc.keys["iperf"]["duration"] != nil {
		t.Error("a line after the refusal was read")
	}
	dropped := "[iperf]\nx\ntarget_port=1\n"
	doc, err = parseWith(bytes.NewReader([]byte(dropped)), want, len(dropped), true)
	if err != nil || doc.lost == nil || doc.lost.Line != 2 || doc.keys["iperf"]["target_port"] != nil {
		t.Errorf("dropped line: lost %+v, err %v; want a stop at line 2 before port", doc.lost, err)
	}
	// an unknown key and a duplicate key stop it too: nothing after them is kept
	for _, text := range []string{"[iperf]\nk1=1\nduration=9\n", "[iperf]\nduration=9\nduration=9\ntarget_port=1\n"} {
		doc, err = parseWith(bytes.NewReader([]byte(text)), want, len(text), true)
		if err != nil || (doc.lost == nil && len(doc.issues) == 0) || doc.keys["iperf"]["target_port"] != nil || len(doc.issues) > 1 {
			t.Errorf("%q: lost %+v, issues %v, err %v; want a stop at the first refusal", text, doc.lost, doc.issues, err)
		}
		if text[8] == 'k' && doc.keys["iperf"]["k1"] != nil {
			t.Errorf("%q: the unknown key was kept", text)
		}
	}
	// the non-strict reader (root's file) still joins continued values
	doc, _ = parseWith(bytes.NewReader([]byte("[iperf]\nport=1\n 2\n")), want, 64, false)
	if e := doc.keys["iperf"]["port"]; e == nil || e.value != "1\n2" {
		t.Errorf("non-strict join changed: %+v", e)
	}
}
