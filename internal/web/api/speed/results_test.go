//go:build !router

package speed_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"nmb/internal/speedstore"
)

type resultsPage struct {
	Results      []map[string]any `json:"results"`
	SkippedCount int64            `json:"skipped_count"`
	NextCursor   *string          `json:"next_cursor"`
}

func (b *bed) results(query string) (resultsPage, answer) {
	b.t.Helper()
	a := b.do("GET", "/api/speed/results"+query, "")
	var p resultsPage
	if a.status == 200 {
		if err := json.Unmarshal(a.body, &p); err != nil {
			b.t.Fatalf("%s: %v", a.body, err)
		}
	}
	return p, a
}

func idOf(r map[string]any) int64 { return int64(r["id"].(float64)) }

// walk pages through every result with limit, appending rows between pages.
func (b *bed) walk(query string, between func()) (ids []int64, skipped int64) {
	b.t.Helper()
	cursor := ""
	for pages := 0; ; pages++ {
		if pages > 1000 {
			b.t.Fatal("endless paging")
		}
		p, a := b.results(query + cursor)
		if a.status != 200 {
			b.t.Fatalf("%d %s", a.status, a.body)
		}
		for _, r := range p.Results {
			ids = append(ids, idOf(r))
		}
		skipped += p.SkippedCount
		if p.NextCursor == nil {
			return ids, skipped
		}
		cursor = "&cursor=" + *p.NextCursor
		if between != nil {
			between()
		}
	}
}

// S02-R12, KF-0111, REQ-RM-0044: 250 rows in pages of 100, newest first, the cursor strictly
// moves, no duplicate or gap while rows are appended between pages; bad cursors and limits.
func TestS02b_ResultsPaging(t *testing.T) {
	b := newBed(t)
	for i := 0; i < 250; i++ {
		b.rows.add(okRow(1_700_000_000_000 + int64(i)*1000))
	}
	p, _ := b.results("?limit=100")
	if len(p.Results) != 100 || idOf(p.Results[0]) != 250 || idOf(p.Results[99]) != 151 || p.NextCursor == nil {
		t.Fatalf("first page: %d rows, cursor %v", len(p.Results), p.NextCursor)
	}
	ids, _ := b.walk("?limit=100", func() { b.rows.add(okRow(1)) })
	want := make([]int64, 0, 250)
	for id := int64(250); id >= 1; id-- {
		want = append(want, id)
	}
	if !slices.Equal(ids, want) {
		t.Fatalf("ids %v", ids)
	}
	if p, _ = b.results(""); len(p.Results) != 20 {
		t.Fatalf("default limit: %d", len(p.Results))
	}
	enc := base64.RawURLEncoding.EncodeToString
	for q, code := range map[string]string{
		"?limit=0": "range", "?limit=101": "range", "?limit=x": "type",
		"?cursor=" + enc([]byte("v2.1.5")):                "pattern",
		"?cursor=" + enc([]byte("v1.1.0")):                "pattern",
		"?cursor=" + enc([]byte("v1.-1.5")):               "pattern",
		"?cursor=" + enc([]byte("v1.01.5")):               "pattern",
		"?cursor=" + enc([]byte("v1.10.5.abc")):           "pattern",
		"?cursor=" + enc([]byte("v1.1.9007199254740992")): "pattern",
		"?cursor=" + enc([]byte("v1.1.5")) + "=":          "pattern",
		"?cursor=" + strings.Repeat("A", 65):              "length",
		"?status=skipped_busy":                            "not_allowed",
		"?page=2":                                         "unknown_param",
	} {
		if _, a := b.results(q); a.status != 400 || a.code(t) != code {
			t.Fatalf("%s: %d %s, want %s", q, a.status, a.body, code)
		}
	}
	if _, a := b.results("?cursor=" + enc([]byte("v1.1.5"))); a.status != 200 {
		t.Fatalf("good cursor: %d %s", a.status, a.body)
	}
}

// S02-R12, fix B4: no next_cursor when the last row reached is the oldest the store has (also
// when the ring dropped the first ids).
func TestS02b_NoCursorAtOldest(t *testing.T) {
	b := newBed(t)
	for i := 0; i < 5; i++ {
		b.rows.add(okRow(int64(i)))
	}
	if p, a := b.results("?limit=5"); len(p.Results) != 5 || p.NextCursor != nil {
		t.Fatalf("all in one page: %s", a.body)
	}
	p, _ := b.results("?limit=3")
	if p, a := b.results("?limit=3&cursor=" + *p.NextCursor); len(p.Results) != 2 || p.NextCursor != nil {
		t.Fatalf("last page: %s", a.body)
	}
	b.rows.rows = b.rows.rows[2:] // the ring dropped ids 1 and 2
	if p, a := b.results("?limit=3"); len(p.Results) != 3 || p.NextCursor != nil {
		t.Fatalf("trimmed ring: %s", a.body)
	}
}

// S02-R12 (B2): ts going back and forth across ids (a clock step on a box without RTC): each
// row once, newest id first, the cursor strict on id.
func TestS02b_FilePagerIdOrderWithNonMonotonicTS(t *testing.T) {
	b := newBed(t)
	for i := 0; i < 37; i++ {
		ts := int64(1_000_000 + (i%5)*7_000_000 - (i%3)*11_000_000)
		b.rows.add(okRow(ts))
	}
	ids, _ := b.walk("?limit=7", nil)
	if len(ids) != 37 {
		t.Fatalf("%d rows: %v", len(ids), ids)
	}
	for i := 1; i < len(ids); i++ {
		if ids[i] >= ids[i-1] {
			t.Fatalf("not strictly newest id first: %v", ids)
		}
	}
}

// S02-R22, REQ-CL-0114, REQ-RE-0097 (N3): skipped_busy is never listed (?status=all
// included), only counted; failed rows carry reason_code and no error text.
func TestS02b_OnlyMeasuredListed(t *testing.T) {
	b := newBed(t)
	reason, text := "engine_error", "panic: secret stack trace"
	for i := 0; i < 30; i++ {
		switch i % 3 {
		case 0:
			b.rows.add(okRow(int64(i)))
		case 1:
			b.rows.add(statusRow(int64(i), "skipped_busy"))
		default:
			r := statusRow(int64(i), "error")
			r.ReasonCode, r.Error = &reason, &text
			b.rows.add(r)
		}
	}
	for q, want := range map[string]int{"": 20, "?status=all": 20, "?status=ok": 10, "?status=error": 10} {
		ids, skipped := b.walk(q+sep(q)+"limit=3", nil)
		if len(ids) != want || skipped != 10 {
			t.Fatalf("%q: %d listed, %d skipped", q, len(ids), skipped)
		}
	}
	p, a := b.results("?status=error&limit=1")
	if p.Results[0]["reason_code"] != reason || strings.Contains(string(a.body), "stack trace") {
		t.Fatalf("failed row %s", a.body)
	}
	if _, ok := p.Results[0]["error"]; ok {
		t.Fatal("error column served")
	}
}

func sep(q string) string {
	if q == "" {
		return "?"
	}
	return "&"
}

// Scan cap: a filter that matches nothing in limit x 4 rows gives an empty page with a cursor
// past what it scanned, and the walk ends.
func TestS02b_ResultsScanCap(t *testing.T) {
	b := newBed(t)
	for i := 0; i < 200; i++ {
		b.rows.add(okRow(int64(i)))
	}
	b.rows.add(statusRow(1, "error"))
	p, _ := b.results("?status=error&limit=1")
	if len(p.Results) != 1 {
		t.Fatalf("%+v", p)
	}
	b.rows.reads = 0
	p, a := b.results("?status=error&limit=2&cursor=" + *p.NextCursor)
	if len(p.Results) != 0 || p.NextCursor == nil || b.rows.reads > 4 {
		t.Fatalf("%s (%d reads)", a.body, b.rows.reads)
	}
	if ids, _ := b.walk("?status=error&limit=2", nil); len(ids) != 1 {
		t.Fatalf("walk %v", ids)
	}
}

// A store that cannot be read is 503, never a made-up empty list.
func TestS02b_ResultsStoreError(t *testing.T) {
	b := newBed(t)
	b.rows.add(okRow(1))
	b.rows.err = errors.New("stick gone")
	if _, a := b.results(""); a.status != 503 || a.code(t) != "unavailable" || strings.Contains(string(a.body), "stick") {
		t.Fatalf("%d %s", a.status, a.body)
	}
}

// S02-R13, S02-R20: member names are the schema's speedtest columns (parsed from C-02's
// schema), every one present, unknown null; raw_json, box_uid, error never served.
func TestS02b_RowIsSchemaColumns(t *testing.T) {
	raw, err := os.ReadFile("testdata/speedtest_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)[strings.Index(string(raw), "(")+1 : strings.LastIndex(string(raw), ");")]
	col := regexp.MustCompile(`(?:^|,)\s*([a-z_0-9]+)\s+(?:INTEGER|TEXT|REAL)`)
	var cols []string
	for _, m := range col.FindAllStringSubmatch(strings.ReplaceAll(body, "\n", ","), -1) {
		cols = append(cols, m[1])
	}
	if len(cols) != len(speedstore.Columns()) {
		t.Fatalf("parsed %d columns, store has %d: %v", len(cols), len(speedstore.Columns()), cols)
	}
	b := newBed(t)
	blob, uid := `{"x":1}`, "box-1"
	r := okRow(5)
	r.RawJSON, r.BoxUID = &blob, &uid
	b.rows.add(r)
	p, a := b.results("")
	got := p.Results[0]
	for _, c := range cols {
		_, present := got[c]
		if hide := c == "raw_json" || c == "box_uid" || c == "error"; present == hide {
			t.Fatalf("column %s present=%v", c, present)
		}
	}
	if len(got) != len(cols)-3 || got["ping_us"] != nil || got["down_bps"] != float64(90_000_000) {
		t.Fatalf("row %s", a.body)
	}
	if strings.Contains(string(a.body), "box-1") {
		t.Fatal("box_uid leaked")
	}
}

// S02-R23: the setup columns pass through as stored codes.
func TestS02b_RowSetupColumnsPassThrough(t *testing.T) {
	b := newBed(t)
	src, kind, cts := "declared", "ethernet", "measured"
	r := okRow(5)
	r.SetupSource, r.UplinkKind, r.ConnectionTypeSource = &src, &kind, &cts
	b.rows.add(r)
	p, _ := b.results("")
	g := p.Results[0]
	if g["setup_source"] != src || g["uplink_kind"] != kind || g["connection_type_source"] != cts {
		t.Fatalf("%v", g)
	}
}

// FuzzS02b_Cursor: the parser never panics, and what it takes round-trips exactly.
func FuzzS02b_Cursor(f *testing.F) {
	enc := base64.RawURLEncoding.EncodeToString
	for _, s := range []string{enc([]byte("v1.0.1")), enc([]byte("v1.5.9007199254740991")), "", "AAAA", "dj", "=", enc([]byte("v2.1.1"))} {
		f.Add(s)
	}
	b := newBed(f)
	b.rows.add(okRow(1), okRow(2))
	f.Fuzz(func(t *testing.T, s string) {
		b.t = t
		_, a := b.results("?cursor=" + url.QueryEscape(s))
		if a.status != 200 && a.status != 400 {
			t.Fatalf("%q: %d %s", s, a.status, a.body)
		}
		if a.status == 200 {
			dec, err := base64.RawURLEncoding.Strict().DecodeString(s)
			parts := strings.Split(string(dec), ".")
			if err != nil || len(parts) != 3 || parts[0] != "v1" {
				t.Fatalf("%q taken", s)
			}
			if _, err := strconv.ParseInt(parts[2], 10, 64); err != nil {
				t.Fatalf("%q taken", s)
			}
		}
	})
}
