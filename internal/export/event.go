package export

// Event is one row of the box's event log (mode changes, its own actions, outages, tests).
type Event struct {
	ID       int64
	TS       int64
	Severity string
	Source   string
	Kind     string
	Detail   string
}

// eventRow writes one row of the event CSV (csv_export.py@7b7b05b:404-408).
func eventRow(w *Writer, e *Event) {
	w.Number(Int(e.ID))
	w.Number(ISOTime(e.TS))
	w.Number(Int(e.TS))
	w.Text(ZoneName)
	w.Text(e.Severity)
	w.Text(e.Source)
	w.Text(e.Kind)
	w.Text(e.Detail)
	localCells(w, &e.TS)
	w.EndRow()
}
