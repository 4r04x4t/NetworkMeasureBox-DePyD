package export

// PingMinute is one stored ping minute of one target, with the target's facts as stored under
// that target id (a target's address never changes, KF-0359). Times of flight are microseconds;
// nil is "not measured" (a minute without an answer has no RTT).
type PingMinute struct {
	TS       int64  // wall ms of the minute's start
	TargetID *int64 // nil where the store has no target table (router files)
	Addr     string
	Label    string
	Role     string
	Sent     int64
	Lost     int64
	RTTMin   *int64
	RTTAvg   *int64
	RTTP95   *int64
	RTTMax   *int64
	Jitter   *int64
}

// lossPlaces: the loss of a minute has 2 decimals (csv_export.py@7b7b05b:166).
const lossPlaces = 2

// pingRow writes one row of the ping CSV (csv_export.py@7b7b05b:164-170, corrected: integer
// rounding, one time form, the setup of every history row in the minute).
func pingRow(w *Writer, m *PingMinute, s *Setup) {
	w.Number(ISOTime(m.TS))
	w.Number(Int(m.TS))
	w.Number(OptInt(m.TargetID))
	w.Text(m.Addr)
	w.Text(m.Label)
	w.Number(Int(m.Sent))
	w.Number(Int(m.Lost))
	w.Number(minuteLoss(m.Sent, m.Lost))
	w.Number(MsFromUs(m.RTTMin))
	w.Number(MsFromUs(m.RTTAvg))
	w.Number(MsFromUs(m.RTTP95))
	w.Number(MsFromUs(m.RTTMax))
	w.Number(MsFromUs(m.Jitter))
	w.Text(m.Role)
	w.Text(ZoneName)
	setupCells(w, s.minute(m.TS))
	localCells(w, &m.TS)
	w.EndRow()
}

// minuteLoss is the loss of a minute in percent. A minute without a ping sent has no loss
// figure (REQ-CL-0152, KF-0484); counts that cannot be true (negative, more lost than sent)
// give none either. A measured 0 is "0.00".
func minuteLoss(sent, lost int64) Num {
	if sent <= 0 || lost < 0 || lost > sent {
		return Num{}
	}
	return Percent(lost, sent, lossPlaces)
}

func setupCells(w *Writer, c SetupCodes) {
	w.Text(c.Mode)
	w.Text(c.Uplink)
	w.Text(c.ISPPath)
	w.Text(c.Source)
}
