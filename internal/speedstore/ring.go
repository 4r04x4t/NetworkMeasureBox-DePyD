package speedstore

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"

	"nmb/internal/statefile"
)

// maxLineBytes bounds one row's line (brief SPD-1 R13): a slot of the run folder holds at least
// one row, and a row never passes the 16 KiB a file may have (procd's fsize).
const maxLineBytes = 4 << 10

// Geometry is a ring's shape: Slots files of at most SlotBytes each.
type Geometry struct {
	Slots     int
	SlotBytes int64
}

// USBGeometry is the stick's ring (brief SPD-1 R14): 64 x 16 KiB = 1 MiB; 16 KiB is procd's fsize
// for nmbd, a write past it ends the process. Without the stick the rows are kept in memory only
// (memring.go; round 2, F2: no file in the run folder's 64 KiB tmpfs).
func USBGeometry() Geometry { return Geometry{Slots: 64, SlotBytes: 16 << 10} }

// maxSlots bounds a geometry (two-digit slot names).
const maxSlots = 100

func (g Geometry) valid() bool {
	return g.Slots >= 2 && g.Slots <= maxSlots && g.SlotBytes >= maxLineBytes && g.SlotBytes <= 16<<10
}

// slotName is the file of slot i: results.NN.jsonl.
func slotName(i int) string { return fmt.Sprintf("results.%02d.jsonl", i) }

// slot is what a ring knows of one file: the ids it holds (0, 0 for none).
type slot struct{ first, last int64 }

// ring is one bounded ring of slot files in a checked folder. The newest slot is the one with
// the highest last id; a full one is followed by the next, which is removed and started afresh
// (brief SPD-1 D6). Not safe for concurrent use: the Store serialises it.
type ring struct {
	dir    *statefile.Dir
	rule   statefile.FileRule
	geo    Geometry
	slots  []slot
	active int
	app    *statefile.Appender
	bad    int64 // lines skipped since the ring was opened (torn, not JSON, not a row)
}

// openRing reads every slot's ids; nothing is written.
func openRing(dir *statefile.Dir, rule statefile.FileRule, geo Geometry) (*ring, error) {
	if !geo.valid() {
		return nil, fmt.Errorf("speedstore: bad ring geometry %+v", geo)
	}
	rule.MaxBytes = geo.SlotBytes
	r := &ring{dir: dir, rule: rule, geo: geo, slots: make([]slot, geo.Slots)}
	for i := range r.slots {
		rows, err := r.readSlot(i)
		if err != nil {
			return nil, err
		}
		if len(rows) > 0 {
			r.slots[i] = slot{first: rows[0].ID, last: rows[len(rows)-1].ID}
		}
		if r.slots[i].last > r.slots[r.active].last {
			r.active = i
		}
	}
	return r, nil
}

// lastID is the highest id the ring holds (0: none).
func (r *ring) lastID() int64 {
	var last int64
	for _, s := range r.slots {
		last = max(last, s.last)
	}
	return last
}

// readSlot gives the rows of slot i in file order; a missing file has none. A line that is not
// a row is skipped and counted.
func (r *ring) readSlot(i int) ([]Row, error) {
	data, err := r.dir.Read(slotName(i), r.rule)
	if statefile.ReasonOf(err) == statefile.ReasonMissing {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rows []Row
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, maxLineBytes), maxLineBytes+1)
	for sc.Scan() {
		row, ok := decodeLine(sc.Bytes())
		if !ok {
			r.bad++
			continue
		}
		rows = append(rows, row)
	}
	if sc.Err() != nil {
		r.bad++
	}
	return rows, nil
}

// decodeLine reads one line strictly: one JSON object, the members of Row only, a valid row.
func decodeLine(line []byte) (Row, bool) {
	var row Row
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if len(line) > maxLineBytes || dec.Decode(&row) != nil || dec.More() || row.ID <= 0 {
		return Row{}, false
	}
	if row.Prepare() != nil {
		return Row{}, false
	}
	return row, true
}

// add appends one encoded row (its line, "\n" included) with the id id. When the active slot has
// no room the row goes into the next slot, which is emptied first; the next slot becomes the
// active one only once the row is in it, so a failed rotation (a full stick) leaves the ring as it
// was and the next add tries again (round 2, F1).
func (r *ring) add(id int64, line []byte) error {
	if r.app == nil {
		app, err := r.dir.OpenAppend(slotName(r.active), r.rule)
		if err != nil {
			return err
		}
		r.app = app
	}
	if r.app.Size()+int64(len(line)) > r.geo.SlotBytes {
		return r.addRotated(id, line)
	}
	if err := r.app.WriteLines(line); err != nil {
		return err
	}
	r.note(r.active, id)
	return nil
}

// addRotated writes the row as the first of the next slot, and only then switches to it.
func (r *ring) addRotated(id int64, line []byte) error {
	next := (r.active + 1) % r.geo.Slots
	if err := r.dir.Remove(slotName(next)); err != nil && statefile.ReasonOf(err) != statefile.ReasonMissing {
		return err
	}
	r.slots[next] = slot{} // its old rows are gone, whatever comes next
	app, err := r.dir.OpenAppend(slotName(next), r.rule)
	if err != nil {
		return err
	}
	if err := app.WriteLines(line); err != nil {
		_ = app.Close()
		return err
	}
	_ = r.app.Close()
	r.app, r.active = app, next
	r.note(next, id)
	return nil
}

// note records that slot i holds id as its newest row.
func (r *ring) note(i int, id int64) {
	s := &r.slots[i]
	if s.first == 0 {
		s.first = id
	}
	s.last = id
}

// rows gives the rows with an id above after, oldest first, at most limit (more: there are
// others after them).
func (r *ring) rows(after int64, limit int) (out []Row, more bool, err error) {
	for _, i := range r.order() {
		if r.slots[i].last <= after {
			continue
		}
		rows, err := r.readSlot(i)
		if err != nil {
			return nil, false, err
		}
		for _, row := range rows {
			if row.ID <= after {
				continue
			}
			if len(out) == limit {
				return out, true, nil
			}
			out = append(out, row)
		}
	}
	return out, false, nil
}

// order is the slots oldest first (by first id; empty slots left out).
func (r *ring) order() []int {
	var idx []int
	for i := range r.geo.Slots {
		j := (r.active + 1 + i) % r.geo.Slots
		if r.slots[j].last != 0 {
			idx = append(idx, j)
		}
	}
	return idx
}

func (r *ring) close() {
	if r.app != nil {
		_ = r.app.Close()
		r.app = nil
	}
}

// maxRows bounds one read of a whole ring (far above what 1 MiB of rows can hold).
const maxRows = 1 << 20
