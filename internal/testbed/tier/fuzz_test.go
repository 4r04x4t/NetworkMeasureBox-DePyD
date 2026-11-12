package tier

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

// FuzzReport feeds Report any go test -json stream (outside input: REQ-RM-1078, brief 2.2; review
// round 3). Report never panics, and when it accepts a stream: one row per top-level test result,
// every silent skip is a not-run row with ReasonUnrecorded (and a violation in run N), only run N
// reports a missing tier line, the same stream gives the same summary, and WriteTSV writes one
// line of twelve columns per row, whatever the names and fields hold.
func FuzzReport(f *testing.F) {
	for _, seed := range []string{
		`{"Action":"output","Package":"nmb/x","Test":"TestA","Output":"    a_test.go:9: NMB-NOT-RUN tier=guest feature=kvm test=TestA reason=kvm-not-usable detail=\"TCG only\"\n"}` + "\n" +
			`{"Action":"skip","Package":"nmb/x","Test":"TestA"}` + "\n" + `{"Action":"pass","Package":"nmb/x","Test":"TestB"}` + "\n",
		`{"Action":"output","Package":"nmb/x","Test":"TestN","Output":"NMB-TIER netns test=TestN\n"}` + "\n" +
			`{"Action":"pass","Package":"nmb/x","Test":"TestN"}` + "\n" + `{"Action":"skip","Package":"nmb/x","Test":"TestS"}` + "\n",
		`{"Action":"output","Package":"nmb/x","Test":"TestA/sub","Output":"NMB-TIER guest test=TestA profile=\"a\tb\nc\" kernel=6\n"}` + "\n" +
			`{"Action":"fail","Package":"nmb/x","Test":"TestA"}` + "\n",
		"not json\n",
	} {
		f.Add([]byte(seed), false)
		f.Add([]byte(seed), true)
	}
	f.Fuzz(func(t *testing.T, data []byte, netns bool) {
		mode := TierUnit
		if netns {
			mode = TierNetns
		}
		sum, err := Report(bytes.NewReader(data), mode)
		if err != nil {
			return
		}
		again, _ := Report(bytes.NewReader(data), mode)
		if !reflect.DeepEqual(sum, again) {
			t.Fatalf("two reports of one stream differ:\n%+v\n%+v", sum, again)
		}
		checkRows(t, sum, mode)
		checkTSV(t, sum.Rows)
	})
}

func checkRows(t *testing.T, sum Summary, mode string) {
	t.Helper()
	rows := map[string]Row{}
	for _, r := range sum.Rows {
		name := r.Package + " " + r.Test
		if _, dup := rows[name]; dup {
			t.Fatalf("two rows for %q", name)
		}
		rows[name] = r
	}
	for _, s := range sum.SilentSkips {
		if r, ok := rows[s]; !ok || r.Result != "not-run" || r.Reason != ReasonUnrecorded {
			t.Fatalf("silent skip %q has row %+v", s, r)
		}
	}
	missing := 0
	for _, v := range sum.Violations {
		if strings.HasSuffix(v, "ran without its NMB-TIER netns line") || strings.HasSuffix(v, "skipped without an NMB-NOT-RUN line") {
			missing++
		}
	}
	if mode != TierNetns && missing > 0 {
		t.Fatalf("run %s reports run N's violations: %q", mode, sum.Violations)
	}
	if mode == TierNetns && missing < len(sum.SilentSkips) {
		t.Fatalf("run N: %d silent skips, %d violations for them", len(sum.SilentSkips), missing)
	}
}

func checkTSV(t *testing.T, rows []Row) {
	t.Helper()
	var b bytes.Buffer
	if err := WriteTSV(&b, rows); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n")
	if len(lines) != len(rows)+1 {
		t.Fatalf("%d rows gave %d lines", len(rows), len(lines))
	}
	for _, l := range lines {
		if n := strings.Count(l, "\t"); n != 11 {
			t.Fatalf("a line with %d tabs: %q", n, l)
		}
	}
}
