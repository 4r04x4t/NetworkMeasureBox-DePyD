package export

import (
	"context"
	"io"
)

// Outage is one row of the outage CSV (csv_export.py@7b7b05b:370-406; brief R-02 3.1 point 4):
// an outage that overlaps the range, with R-01's split of its time (counted against the line,
// inside the box's own action windows) and the setup at its start.
type Outage struct {
	ID      int64
	StartTS int64
	EndTS   *int64 // nil: still open (ONGOING)
	Cause   string
	// Own: the box's own outage (R-01: it began in an own action window and its time outside the
	// windows is below the ISP minimum); cause_kind "own", else "isp".
	Own       bool
	CountedMs int64
	OwnMs     int64
	Setup     SetupCodes
}

// ongoing is end_time_iso of an open outage.
const ongoing = "ONGOING"

// WriteOutages writes the outage CSV, oldest first (key: start time, id). The caller gives it to
// the logged-in owner only (REQ-CL-0015).
func WriteOutages(ctx context.Context, out io.Writer, src Pager[Outage]) error {
	return write(ctx, out, OutageColumns(), oldestFirst, src, outageRow)
}

func outageRow(w *Writer, o *Outage) {
	w.Number(Int(o.ID))
	w.Number(ISOTime(o.StartTS))
	if o.EndTS == nil {
		w.Text(ongoing)
	} else {
		w.Number(ISOTime(*o.EndTS))
	}
	w.Number(Int(o.StartTS))
	w.Number(OptInt(o.EndTS))
	if o.EndTS != nil && *o.EndTS >= o.StartTS {
		d := *o.EndTS - o.StartTS
		w.Number(SecondsFromMs(&d))
	} else {
		w.Number(Num{})
	}
	w.Text(o.Cause)
	if o.Own {
		w.Text("own")
	} else {
		w.Text("isp")
	}
	counted, own := max(0, o.CountedMs), max(0, o.OwnMs)
	w.Number(SecondsFromMs(&counted))
	w.Number(SecondsFromMs(&own))
	setupCells(w, o.Setup)
	w.Number(localTime(o.StartTS))
	if o.EndTS != nil {
		w.Number(localTime(*o.EndTS))
	} else {
		w.Number(Num{})
	}
	w.Text(zoneName(o.StartTS))
	w.EndRow()
}
