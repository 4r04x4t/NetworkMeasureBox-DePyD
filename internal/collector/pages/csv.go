//go:build !router

package pages

import (
	"encoding/csv"
	"net/http"

	"nmb/internal/collector/store"
)

// csvHeader is Python's: box_uid and its 32 speed columns in its order (SPEED_COLS).
var csvHeader = []string{"box_uid", "src_id", "ts", "trigger", "status", "engine", "server_id", "server_name",
	"server_host", "server_location", "down_bps", "up_bps", "ping_us", "jitter_us", "loss_pct", "down_loaded_lat_ms",
	"up_loaded_lat_ms", "bufferbloat_grade", "connection_type", "client_ip", "client_ipv6", "result_url", "error",
	"bound_iface", "cycle_ts", "duration_ms", "nmb_version", "box_mode", "client_ip_source", "server_ip",
	"uplink_kind", "isp_path", "setup_source"}

// csv writes the box's speed tests in pages of store.CSVPage rows: each page is read under the
// store's lock and written after it, so a slow download never holds a read open (brief 5.6).
// The file name carries the validated id only.
func (h *Handler) csv(w http.ResponseWriter, uid string) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+uid+`-speedtests.csv"`)
	cw := csv.NewWriter(w)
	_ = cw.Write(csvHeader)
	rec := make([]string, len(csvHeader))
	for c := store.FirstCSV(); !c.Done; {
		rows, next, err := h.o.Store.CSVPageOf(uid, c)
		if err != nil {
			return // the download ends short; the client sees a cut file, never made-up rows
		}
		for _, row := range rows {
			_ = cw.Write(record(rec, row))
		}
		cw.Flush()
		c = next
	}
}

func record(rec []string, row []store.Cell) []string {
	for i := range rec {
		rec[i] = ""
		if i < len(row) {
			rec[i] = csvCell(row[i])
		}
	}
	return rec
}

// csvCell is one value as a spreadsheet must not evaluate it: a text that begins with = + - @
// or a tab or carriage return gets a leading apostrophe (OWASP's rule). Numbers stay numbers.
func csvCell(c store.Cell) string {
	if c.Null {
		return ""
	}
	if c.Text == "" || c.Number {
		return c.Text
	}
	switch c.Text[0] {
	case '=', '+', '-', '@', '\t', '\r', '\n':
		return "'" + c.Text
	}
	return c.Text
}
