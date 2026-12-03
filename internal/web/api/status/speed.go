//go:build !router

package status

import (
	"bytes"
	"encoding/json"

	"nmb/internal/speedstore"
)

// The speed members (brief 4.1, S02-R13, R22): latest_speedtest is the newest row with status
// ok, speed_tests the newest speedTestsShown rows that are real attempts (ok or error;
// skipped_busy rows are not listed). They are read only when the store's newest id moved, at
// most scanRows rows back. A store that cannot be read gives null members (S02-R03); a row of
// any content is passed through as its columns, never judged (KF-0196).

const (
	speedTestsShown = 10
	scanRows        = 200
	statusOK        = "ok"
	statusError     = "error"
)

// speedMembers: nil latest is null; nil tests is null (the store could not be read).
type speedMembers struct {
	latest json.RawMessage
	tests  []json.RawMessage
}

// readSpeed reads the newest rows, newest first; ok false: the store could not be read.
func readSpeed(rows Rows) (speedMembers, bool) {
	if rows == nil {
		return speedMembers{}, true
	}
	top := rows.LastID()
	out := speedMembers{tests: []json.RawMessage{}}
	if top <= 0 {
		return out, true
	}
	lo := max(top-scanRows, 0)
	got, err := span(rows, lo, top)
	if err != nil {
		return speedMembers{}, false
	}
	for i := len(got) - 1; i >= 0; i-- {
		r := &got[i]
		if r.Status != statusOK && r.Status != statusError {
			continue
		}
		if len(out.tests) < speedTestsShown {
			out.tests = append(out.tests, publicRow(r))
		}
		if out.latest == nil && r.Status == statusOK {
			out.latest = publicRow(r)
		}
		if out.latest != nil && len(out.tests) == speedTestsShown {
			break
		}
	}
	return out, true
}

// span reads the rows with ids in (lo, hi], oldest first, in short reads.
func span(rows Rows, lo, hi int64) ([]speedstore.Row, error) {
	var out []speedstore.Row
	after := lo
	for after < hi {
		p, err := rows.Rows(after, int(min(hi-after, speedstore.MaxPageRows)))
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
	return out, nil
}

// hidden are the columns never served (brief section 7, R20, B1): the engine's raw output, the
// box's id and the free-text error (a failure shows reason_code only).
func hidden(col string) bool { return col == "raw_json" || col == "box_uid" || col == "error" }

// publicRow is a row as the answers show it (A5): every served column of the schema in the
// table's order, a value not known as null. The same rule as the speed area's (S-02b).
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
	b.WriteByte('}')
	return b.Bytes()
}
