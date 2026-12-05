//go:build !router

package pages

import (
	"bytes"
	"compress/gzip"
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"

	"nmb/internal/collector/store"
)

func gzipLen(s string) int {
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, 9)
	_, _ = zw.Write([]byte(s))
	_ = zw.Close()
	return buf.Len()
}

func budgetOf(raw []byte, class string) (map[string]int, error) {
	var all map[string]json.RawMessage
	if err := json.Unmarshal(raw, &all); err != nil {
		return nil, err
	}
	var b map[string]int
	if err := json.Unmarshal(all[class], &b); err != nil || b["shell_first_page"] == 0 {
		return nil, errors.New("no budget class " + class)
	}
	return b, nil
}

func TestCSVFormulaSafeAndPython33Columns(t *testing.T) {
	h := newHandler(t)
	w := get(h, "/box/"+uid+"/speedtests.csv", pass)
	if w.Code != 200 || w.Header().Get("Content-Disposition") != `attachment; filename="`+uid+`-speedtests.csv"` {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Content-Disposition"))
	}
	recs, err := csv.NewReader(strings.NewReader(w.Body.String())).ReadAll()
	if err != nil || len(recs) != 4 || len(recs[0]) != 33 {
		t.Fatalf("records %d, columns %d, %v", len(recs), len(recs[0]), err)
	}
	all := w.Body.String()
	for _, want := range []string{"'-2+3", "'@SUM(A1)"} {
		if !strings.Contains(all, want) {
			t.Errorf("cell %q not made safe", want)
		}
	}
	if recs[1][1] != "1" || recs[1][10] != "90000000" {
		t.Errorf("numbers changed: %v", recs[1][:11])
	}
}

func TestCSVCellRule(t *testing.T) {
	cases := []struct {
		c    store.Cell
		want string
	}{
		{store.Cell{Null: true}, ""},
		{store.Cell{Text: "-5", Num: -5, Number: true, Int: true}, "-5"},
		{store.Cell{Text: "-5"}, "'-5"},
		{store.Cell{Text: "=1+1"}, "'=1+1"},
		{store.Cell{Text: "\tx"}, "'\tx"},
		{store.Cell{Text: "plain"}, "plain"},
	}
	for _, c := range cases {
		if got := csvCell(c.c); got != c.want {
			t.Errorf("%+v: %q, want %q", c.c, got, c.want)
		}
	}
}

func TestChartLeavesUnmeasuredOut(t *testing.T) {
	rows := []store.SpeedRow{
		{TS: store.Cell{Text: "2000", Num: 2000, Number: true, Int: true}, Down: store.Cell{Null: true}, Up: store.Cell{Null: true}},
		{TS: store.Cell{Text: "1000", Num: 1000, Number: true, Int: true}, Down: store.Cell{Text: "8e6", Num: 8e6, Number: true}, Up: store.Cell{Null: true}},
	}
	c := chartOf(rows)
	if c.Empty || c.Down != "0.0,0.0" || c.Up != "" {
		t.Fatalf("%+v", c)
	}
	if !chartOf(nil).Empty {
		t.Fatal("no rows, but a chart")
	}
}

func FuzzParseFilter(f *testing.F) {
	f.Add("engine=rtr&result=ok&from=2026-01-01&until=2026-02-01")
	f.Add("engine=%27%3B&from=99999-01-01")
	f.Fuzz(func(t *testing.T, q string) {
		v, err := url.ParseQuery(q)
		if err != nil {
			return
		}
		ff := parseFilter(v)
		if ff.Engine != "" && !validEngine(ff.Engine) {
			t.Fatal("engine passed unchecked")
		}
		if again := parseFilter(mustQuery(t, ff.query())); again != ff {
			t.Fatalf("query round trip: %+v %+v", ff, again)
		}
	})
}

func mustQuery(t *testing.T, q string) url.Values {
	v, err := url.ParseQuery(strings.TrimPrefix(q, "?"))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func FuzzPickLangAndPath(f *testing.F) {
	f.Add("hu", "de-DE,de;q=0.9", "/box/nmb-abcd-efgh-jkmn")
	f.Fuzz(func(t *testing.T, q, accept, p string) {
		if l := pickLang(q, accept); l < 0 || int(l) >= len(langs) {
			t.Fatal("language out of range")
		}
		if uid, ok := boxUID(p); ok && strings.ContainsAny(uid, "/.%\\") {
			t.Fatalf("path id %q taken", uid)
		}
	})
}
