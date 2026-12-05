//go:build !router

package speed

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"

	"nmb/internal/export"
	"nmb/internal/speed/cross"
	"nmb/internal/speed/ookla"
	"nmb/internal/speedstore"
	"nmb/internal/web/server"
)

// speed.results (A3, S02-R12, R22): rows newest first by id, a strict cursor, limit 1..100.
// Only real attempts are listed (status ok or error; ?status=all is both and never
// skipped_busy); the other rows the page passed over are counted in skipped_count. A call reads
// at most limit x scanFactor ids, so a filter never makes one page read the whole store; when it
// finds fewer rows it still gives next_cursor past what it scanned, and an empty page with a
// cursor is valid (the client goes on).

const (
	scanFactor = 4
	readChunk  = speedstore.MaxPageRows
)

// resultsBody is the answer.
type resultsBody struct {
	Results      []json.RawMessage `json:"results"`
	SkippedCount int64             `json:"skipped_count"`
	NextCursor   string            `json:"next_cursor,omitempty"`
}

func (a *Area) serveResults(r *server.Request) server.Answer {
	limit := int64(defaultLimit)
	if r.Query.Has("limit") {
		limit = r.Query.Int("limit")
	}
	want := statusAll
	if r.Query.Has("status") {
		want = r.Query.Str("status")
	}
	var before export.Key
	if r.Query.Has("cursor") {
		k, ok := parseCursor(a.cursorV(), r.Query.Str("cursor"))
		if !ok {
			return refuse(server.CodePattern, "cursor", "the cursor is not one this box gave", nil)
		}
		before = k
	}
	page, err := a.page(before, int(limit), want)
	if err != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the speed rows cannot be read"}}
	}
	return server.Answer{Body: page}
}

// listed: the row is a real attempt the filter wants.
func listed(status, want string) bool {
	if status != statusOK && status != statusError {
		return false
	}
	return want == statusAll || want == status
}

// page is one page below before (not valid: from the newest row).
func (a *Area) page(before export.Key, limit int, want string) (resultsBody, error) {
	out := resultsBody{Results: []json.RawMessage{}}
	oldest, err := a.oldestID()
	if err != nil || oldest == 0 {
		return out, err
	}
	top := a.d.Rows.LastID()
	if before.Valid {
		top = min(top, before.ID-1)
	}
	budget := int64(limit * scanFactor)
	var last export.Key
	for top >= oldest && budget > 0 && len(out.Results) < limit {
		lo := max(top-min(budget, readChunk), oldest-1)
		rows, err := a.span(lo, top)
		if err != nil {
			return out, err
		}
		budget -= top - lo
		if k := out.take(rows, limit, want); k.Valid {
			last = k
		}
		if len(out.Results) < limit {
			last = export.Key{TS: last.TS, ID: lo + 1, Valid: true} // the whole span was scanned
		}
		top = lo
	}
	if last.Valid && last.ID > oldest {
		out.NextCursor = encodeCursor(a.cursorV(), last)
	}
	return out, nil
}

// take adds the listed rows, newest first, until limit; the key of the last row looked at.
func (out *resultsBody) take(rows []speedstore.Row, limit int, want string) export.Key {
	var last export.Key
	for i := len(rows) - 1; i >= 0 && len(out.Results) < limit; i-- {
		row := &rows[i]
		last = export.Key{TS: row.TS, ID: row.ID, Valid: true}
		if listed(row.Status, want) {
			out.Results = append(out.Results, publicRow(row))
		} else if row.Status != statusOK && row.Status != statusError {
			out.SkippedCount++
		}
	}
	return last
}

// oldestID is the id of the oldest row the store still has (0: none).
func (a *Area) oldestID() (int64, error) {
	p, err := a.d.Rows.Rows(0, 1)
	if err != nil || len(p.Rows) == 0 {
		return 0, err
	}
	return p.Rows[0].ID, nil
}

// span reads the rows with ids in (lo, hi], oldest first, in short reads (the store cuts a page
// by bytes, so it may take more than one).
func (a *Area) span(lo, hi int64) ([]speedstore.Row, error) {
	var out []speedstore.Row
	after := lo
	for after < hi {
		p, err := a.d.Rows.Rows(after, int(min(hi-after, readChunk)))
		if err != nil {
			return nil, err
		}
		moved := false
		for _, row := range p.Rows {
			if row.ID > after && row.ID <= hi {
				out = append(out, row)
				after, moved = row.ID, true
			}
		}
		if !moved || !p.More {
			break
		}
	}
	slices.SortFunc(out, func(x, y speedstore.Row) int { return cmpInt(x.ID, y.ID) })
	return out, nil
}

func cmpInt(x, y int64) int {
	switch {
	case x < y:
		return -1
	case x > y:
		return 1
	}
	return 0
}

// hidden are the columns never served (brief section 7, R20, B1): the engine's raw output, the
// box's id and the free-text error (a failure shows reason_code only).
func hidden(col string) bool { return col == "raw_json" || col == "box_uid" || col == "error" }

// publicRow is a row as the answers show it (A5, S02-R13): every served column of the schema
// in the table's order, a value not known as null.
func publicRow(row *speedstore.Row) json.RawMessage {
	raw, err := json.Marshal(row)
	if err != nil {
		return json.RawMessage("null")
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return json.RawMessage("null")
	}
	var b bytes.Buffer
	b.WriteByte('{')
	first := true
	for _, col := range speedstore.Columns() {
		if hidden(col) {
			continue
		}
		if !first {
			b.WriteByte(',')
		}
		first = false
		name, _ := json.Marshal(col)
		b.Write(name)
		b.WriteByte(':')
		if v, ok := m[col]; ok {
			b.Write(v)
		} else {
			b.WriteString("null")
		}
	}
	if fb := fallbackOf(row); fb != nil {
		b.WriteString(`,"server_fallback":`)
		v, _ := json.Marshal(fb)
		b.Write(v)
	}
	writeCross(&b, row)
	b.WriteByte('}')
	return b.Bytes()
}

// fallbackOf is an Ookla row's server failover (OOKLA-FAILOVER): the id first asked for, why it
// failed and the id used; nil when the first server answered. Only these members of raw_json.
func fallbackOf(row *speedstore.Row) map[string]any {
	if row.Engine != ookla.Code || row.RawJSON == nil {
		return nil
	}
	from, why, used, ok := ookla.FallbackOf([]byte(*row.RawJSON))
	if !ok {
		return nil
	}
	return map[string]any{"from": from, "reason": string(why), "used": used}
}

// writeCross adds the run's other traffic (G7a) when it was measured: only these members of
// raw_json's cross_traffic member, as plain numbers and a flag.
func writeCross(b *bytes.Buffer, row *speedstore.Row) {
	if row.RawJSON == nil {
		return
	}
	f, ok := cross.FromRaw([]byte(*row.RawJSON))
	if !ok {
		return
	}
	fmt.Fprintf(b, `,"cross_other_bytes":%d,"cross_other_bps":%d,"cross_disturbed":%t`, f.OtherBytes, f.OtherBps, f.Disturbed)
}

// cursorV is the cursor version of the rows' source: v2 on the history database.
func (a *Area) cursorV() string {
	if a.d.HistoryRows {
		return cursorV2
	}
	return cursorVersion
}
