package speedstore

// statusSkipped is the status of a row that measured nothing and used no server.
const statusSkipped = "skipped_busy"

// lastRunSlots bounds how many of the stick's newest slot files are read for LastRun when the
// stick comes (each at most 16 KiB).
const lastRunSlots = 2

// LastRun is the time (the row's ts, wall ms) of the newest row that is not skipped: the last
// time an engine ran, as far as this run and the stick's newest rows know it (package M-04b,
// brief M-04b R11). ok is false when no such row is known. The stick is a removable medium: the
// caller bounds what the answer may do.
func (s *Store) LastRun() (ts int64, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastRun, s.lastRun > 0
}

// noteRun keeps the newest run's time (s.mu held).
func (s *Store) noteRun(row Row) {
	if row.Status != statusSkipped && row.TS > s.lastRun {
		s.lastRun = row.TS
	}
}

// noteStickRuns reads the stick's newest slots for the newest row that is not skipped (s.mu
// held; when the stick was opened). A slot that cannot be read ends the search: not known.
func (s *Store) noteStickRuns() {
	order := s.usb.order()
	for n := 0; n < lastRunSlots && n < len(order); n++ {
		rows, err := s.usb.readSlot(order[len(order)-1-n])
		if err != nil {
			return
		}
		before := s.lastRun
		for _, row := range rows {
			s.noteRun(row)
		}
		if s.lastRun != before {
			return
		}
	}
}
