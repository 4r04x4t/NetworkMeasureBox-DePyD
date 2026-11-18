package status

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"nmb/internal/ipc"
	"nmb/internal/testbed/tier"
)

// The figures of T-C03-81 and O-F04-353, written out: a status record is at most 63 KiB, so that
// with its answer envelope it fits one 64 KiB frame; a text value is cut to 2 KiB (brief 3.1.9).
const (
	recordLimit = 64512
	textLimit   = 2048
)

// markerForm is brief 3.1.9's field-level marker at the end of a cut text.
var markerForm = regexp.MustCompile(`(?s)^(.*)…\[cut ([0-9]+) bytes\]$`)

// wantCut fails unless got is orig cut as a text field: a prefix of orig, then the marker with
// the number of encoded bytes removed, the whole at most 2 KiB encoded and no shorter than one
// more character would allow.
func wantCut(t *testing.T, got, orig string) {
	t.Helper()
	m := markerForm.FindStringSubmatch(got)
	if m == nil || !strings.HasPrefix(orig, m[1]) {
		t.Fatalf("not a cut of the text: %d bytes, ending %q", len(got), got[max(0, len(got)-32):])
	}
	n, _ := strconv.Atoi(m[2])
	encOrig, _ := ipc.Marshal(orig)
	encKept, _ := ipc.Marshal(m[1])
	encGot, _ := ipc.Marshal(got)
	if n != len(encOrig)-len(encKept) {
		t.Fatalf("marker says %d bytes cut, %d were", n, len(encOrig)-len(encKept))
	}
	if size := len(encGot) - 2; size > textLimit || size < textLimit-7 {
		t.Fatalf("the cut text is %d encoded bytes, want at most %d and at least %d", size, textLimit, textLimit-7)
	}
}

// fill gives details members of short texts (none cut as a text) that make a record of base
// bytes with empty details exactly target bytes long.
func fill(base, target int) []Member {
	extra := target - base // the bytes between the braces of details
	k := extra/1010 + 1
	texts := extra - k*len(`"m000":""`) - (k - 1)
	out := make([]Member, k)
	for i := range out {
		l := texts / k
		if i == 0 {
			l += texts % k
		}
		out[i] = Member{Name: fmt.Sprintf("m%03d", i), Value: strings.Repeat("x", l)}
	}
	return out
}

// baseSize is the size of the publisher's next record with empty details.
func baseSize(t *testing.T, p *Publisher) int {
	t.Helper()
	if err := p.Publish(Update{State: StateOK}); err != nil {
		t.Fatal(err)
	}
	b, err := p.Record()
	if err != nil {
		t.Fatal(err)
	}
	return len(b)
}

func publishSized(t *testing.T, p *Publisher, base, target int) Record {
	t.Helper()
	if err := p.Publish(Update{State: StateOK, Details: fill(base, target)}); err != nil {
		t.Fatal(err)
	}
	b, err := p.Record()
	if err != nil {
		t.Fatal(err)
	}
	rec, err := Decode(b)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if len(b) > recordLimit {
		t.Fatalf("a record of %d bytes, over 63 KiB", len(b))
	}
	return rec
}

// T-C03-81 (O-F04-353; review round 2, contract 2): the bound is 63 KiB, the figure written out.
// A record of exactly 64,512 bytes is not cut; one byte more is cut; and a record that would be
// 65,530 bytes, which fits 64 KiB but not 64 KiB with its answer envelope, is cut and served by
// status.get inside one frame (with a 64 KiB bound status.get answered internal, and every reader
// showed the component as unknown for good).
func TestRecordBoundAt63KiB(t *testing.T) {
	clk := newClock()
	p := publisher(t, clk, 1)
	base := baseSize(t, p)
	if rec := publishSized(t, p, base, recordLimit); rec.DetailsCut {
		t.Fatal("a record of exactly 64,512 bytes was cut")
	}
	if b, _ := p.Record(); len(b) != recordLimit {
		t.Fatalf("the record is %d bytes, want exactly %d", len(b), recordLimit)
	}
	if rec := publishSized(t, p, base, recordLimit+1); !rec.DetailsCut {
		t.Fatal("a record of 64,513 bytes was not cut")
	}
	publishSized(t, p, base, 65530)
	sb := serve(t, clk, p)
	ctx := tier.RealDeadline(t, 30*time.Second)
	if v := Get(ctx, clk, sb.dial(t), "netd"); !v.Known || !v.Record.DetailsCut {
		t.Fatalf("status.get of a record that was 65,530 bytes: %+v", v.Reason)
	}
}

// T-C03-81 with brief 3.1.9's values rule (brief 3.11.3; review round 2, contract 4): when the
// record must be cut, a text value over 2 KiB is cut first, as a text field with the marker, so
// one long value does not drop the members after it; the cut is at a character boundary and
// never inside an escape (texts of quotes, of control characters and of two-byte characters);
// members that are no text are dropped whole from the last back. A record that fits keeps a long
// text whole.
func TestDetailsCutByTheValuesRule(t *testing.T) {
	clk := newClock()
	p := publisher(t, clk, 1)
	long := strings.Repeat("x", 65<<10)
	quotes, controls, accents := strings.Repeat(`"`, 40000), strings.Repeat("\x01", 20000), strings.Repeat("é", 40000)
	err := p.Publish(Update{State: StateOK, Details: []Member{{Name: "long", Value: long}, {Name: "quotes", Value: quotes},
		{Name: "controls", Value: controls}, {Name: "accents", Value: accents}, {Name: "after", Value: 7}}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := p.Record()
	rec, err := Decode(b)
	var d map[string]any
	if err != nil || !rec.DetailsCut || json.Unmarshal(rec.Details, &d) != nil || d["after"] != float64(7) {
		t.Fatalf("one long text dropped the members after it: %v, %d members", err, len(d))
	}
	for name, orig := range map[string]string{"long": long, "quotes": quotes, "controls": controls, "accents": accents} {
		got, _ := d[name].(string)
		wantCut(t, got, orig)
	}
	small := strings.Repeat("y", 3<<10)
	if err := p.Publish(Update{State: StateOK, Details: []Member{{Name: "text", Value: small}}}); err != nil {
		t.Fatal(err)
	}
	b, _ = p.Record()
	if rec, err := Decode(b); err != nil || rec.DetailsCut || !strings.Contains(string(rec.Details), small) {
		t.Fatalf("a record that fits was cut: %v, cut %v", err, rec.DetailsCut)
	}
}
