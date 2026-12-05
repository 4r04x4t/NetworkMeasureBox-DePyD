package export

import (
	"bytes"
	"context"
	"encoding/csv"
	"strings"
	"testing"

	"nmb/internal/speedstore"
)

// The detailed CSV has every stored column (raw_json flattened), units in the header, one fixed
// order of raw columns over the file, formula-safe cells and the cut counted.
func TestWriteSpeedDetailed(t *testing.T) {
	i := func(v int64) *int64 { return &v }
	s := func(v string) *string { return &v }
	big := `{"a":[` + strings.Repeat(`1,`, 20) + `1]}`
	rows := []speedstore.Row{
		{ID: 2, TS: 1_796_000_000_000, Status: "ok", Engine: "ookla", DownBps: i(94_000_000), RawJSON: s(`{"z":1,"server":{"name":"=cmd|x","id":7}}`)},
		{ID: 1, TS: 1_795_000_000_000, Status: "error", Engine: "librespeed", Error: s("timeout"), RawJSON: s(big)},
		{ID: 0, TS: 1_794_000_000_000, Status: "error", Engine: "iperf3", RawJSON: s("not json")},
	}
	var b bytes.Buffer
	if err := WriteSpeedDetailed(context.Background(), &b, rows); err != nil {
		t.Fatal(err)
	}
	recs, err := csv.NewReader(&b).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	col := checkDetailedHeader(t, recs[0])
	if len(recs) != 4 || recs[1][col["down_bps [bit/s]"]] != "94000000" || recs[1][col["raw.server.id"]] != "7" ||
		recs[2][col["raw_cut"]] != "5" || recs[3][col["raw_cut"]] != "1" || recs[2][col["error"]] != "timeout" || recs[1][col["ping_us [µs]"]] != "" {
		t.Errorf("rows %v", recs)
	}
	if v := recs[1][col["raw.server.name"]]; strings.HasPrefix(v, "=") {
		t.Errorf("formula not defused: %q", v)
	}
	n := 0
	for _, c := range speedstore.Columns() {
		if c != "raw_json" {
			n++
		}
	}
	if len(DetailedColumns()) != n+2 {
		t.Errorf("stored columns %d, want %d", len(DetailedColumns()), n+2)
	}
}

// checkDetailedHeader: the stored and flattened raw columns with units, no raw_json cell, arrays
// cut at their bound; it returns the column of each name.
func checkDetailedHeader(t *testing.T, head []string) map[string]int {
	t.Helper()
	col := map[string]int{}
	for i, h := range head {
		col[h] = i
	}
	for _, want := range []string{"timestamp_iso", "id", "down_bps [bit/s]", "ping_us [µs]", "ts [ms since 1970 UTC]", "raw_cut", "raw.server.name",
		"raw.server.id", "raw.z", "raw.a.0", "raw.a.15"} {
		if _, ok := col[want]; !ok {
			t.Errorf("no column %q in %v", want, head)
		}
	}
	if _, ok := col["raw_json"]; ok {
		t.Error("raw_json is a cell")
	}
	if _, ok := col["raw.a.16"]; ok {
		t.Error("array past the bound")
	}
	return col
}
