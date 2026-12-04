package export

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"

	"nmb/internal/speedstore"
)

// The detailed speed test CSV (package EXPORTS; Python's /export/speedtests_detailed.csv): every
// stored column of a speed test row in F-04b 3.5.5's order, with its unit in the header, then
// every member of the engine's raw answer (raw_json) flattened to raw.<path> columns. The raw
// columns are the union over the file's rows in sorted order, so one file has one fixed order;
// a row without a member leaves its cell empty. Bounded: MaxRawColumns columns, MaxRawDepth
// levels and MaxRawIndex items of an array; what is past a bound is counted in raw_cut.

// The bounds of the raw columns.
const (
	MaxRawColumns  = 300
	MaxRawDepth    = 6
	MaxRawIndex    = 16
	maxDetailedRaw = 256 << 10 // a raw answer above this is not read (counted in raw_cut)
)

// detailedUnits are the units of the stored columns that have one (in the header as
// "name [unit]"); the others are text, codes, counts or ids.
var detailedUnits = map[string]string{
	"ts": "ms since 1970 UTC", "cycle_ts": "ms since 1970 UTC", "client_ip_checked_ts": "ms since 1970 UTC",
	"down_bps": "bit/s", "up_bps": "bit/s", "ping_us": "µs", "jitter_us": "µs", "loss_pct": "%",
	"down_loaded_lat_ms": "ms", "up_loaded_lat_ms": "ms", "bufferbloat_delta_ms": "ms", "duration_ms": "ms",
	"bytes_down": "bytes", "bytes_up": "bytes", "gate_peak_kbps": "kbit/s", "cpu_peak_pct": "%",
}

// DetailedColumns are the stored columns of the detailed CSV with their units (raw_json is
// written as raw.* columns, not as one cell).
func DetailedColumns() []string {
	out := []string{"timestamp_iso"}
	for _, c := range speedstore.Columns() {
		if c == "raw_json" {
			continue
		}
		if u, ok := detailedUnits[c]; ok {
			c += " [" + u + "]"
		}
		out = append(out, c)
	}
	return append(out, "raw_cut")
}

// WriteSpeedDetailed writes rows (in the given order) as the detailed CSV.
func WriteSpeedDetailed(ctx context.Context, out io.Writer, rows []speedstore.Row) error {
	flat := make([]map[string]string, len(rows))
	cut := make([]int, len(rows))
	seen := map[string]bool{}
	for i := range rows {
		flat[i], cut[i] = flattenRaw(rows[i].RawJSON)
		for k := range flat[i] {
			seen[k] = true
		}
	}
	raw := make([]string, 0, len(seen))
	for k := range seen {
		raw = append(raw, k)
	}
	sort.Strings(raw)
	if len(raw) > MaxRawColumns {
		for i := range flat {
			cut[i] += countKeys(flat[i], raw[MaxRawColumns:])
		}
		raw = raw[:MaxRawColumns]
	}
	w := NewWriter(out, Plain())
	for _, h := range DetailedColumns() {
		w.Text(h)
	}
	for _, k := range raw {
		w.Text("raw." + k)
	}
	w.EndRow()
	for i := range rows {
		if i%PageRows == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		detailedRow(w, &rows[i], cut[i])
		for _, k := range raw {
			w.Text(flat[i][k])
		}
		w.EndRow()
	}
	return w.Flush()
}

// detailedRow writes the stored columns of r in Columns' order (raw_json left out) and raw_cut.
func detailedRow(w *Writer, r *speedstore.Row, cut int) {
	w.Number(ISOTime(r.TS))
	v := reflect.ValueOf(r).Elem()
	t := v.Type()
	byName := make(map[string]reflect.Value, t.NumField())
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		byName[name] = v.Field(i)
	}
	for _, c := range speedstore.Columns() {
		if c == "raw_json" {
			continue
		}
		f, ok := byName[c]
		if !ok {
			w.Text("")
			continue
		}
		w.Text(cellOf(f))
	}
	w.Number(Int(int64(cut)))
}

// cellOf is a field's text: empty for nil (not measured), numbers as Go writes them.
func cellOf(f reflect.Value) string {
	if f.Kind() == reflect.Pointer {
		if f.IsNil() {
			return ""
		}
		f = f.Elem()
	}
	switch f.Kind() {
	case reflect.Int64, reflect.Int:
		return strconv.FormatInt(f.Int(), 10)
	case reflect.Float64:
		return strconv.FormatFloat(f.Float(), 'f', -1, 64)
	case reflect.String:
		return f.String()
	}
	return ""
}

// flattenRaw is the raw answer's members by path (a.b, a.0.c) and how many were past a bound.
// Not JSON, or too large: nothing, one cut.
func flattenRaw(raw *string) (map[string]string, int) {
	out := map[string]string{}
	if raw == nil || *raw == "" {
		return out, 0
	}
	if len(*raw) > maxDetailedRaw {
		return out, 1
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(*raw)))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return out, 1
	}
	cut := 0
	var walk func(path string, v any, depth int)
	walk = func(path string, v any, depth int) {
		if depth > MaxRawDepth {
			cut++
			return
		}
		switch x := v.(type) {
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				walk(join(path, k), x[k], depth+1)
			}
		case []any:
			n := min(len(x), MaxRawIndex)
			cut += len(x) - n
			for i, e := range x[:n] {
				walk(join(path, strconv.Itoa(i)), e, depth+1)
			}
		case nil:
			out[path] = ""
		case json.Number:
			out[path] = x.String()
		case bool:
			out[path] = strconv.FormatBool(x)
		case string:
			out[path] = x
		}
	}
	walk("", v, 0)
	return out, cut
}

func join(path, k string) string {
	if path == "" {
		return k
	}
	return path + "." + k
}

// countKeys is how many of keys m has.
func countKeys(m map[string]string, keys []string) int {
	n := 0
	for _, k := range keys {
		if _, ok := m[k]; ok {
			n++
		}
	}
	return n
}
