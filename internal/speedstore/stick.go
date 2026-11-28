package speedstore

// Check looks for the stick (brief SPD-1 R15, D7): at start, every minute, and before each write
// to it. A stick that came is opened, given the rows in memory it lacks and the counters counted
// in memory; one that went is forgotten. It never fails: what cannot be done is an error code of
// Facts.
func (s *Store) Check() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.o.Stick == nil || s.sealed.Load() {
		return
	}
	dir, err := s.o.Stick()
	if err == nil && s.sealed.Load() {
		_ = dir.Close() // sealed while the look waited: nothing is opened or written any more
		return
	}
	if s.usbDir != nil {
		if err != nil {
			s.detach(false) // gone (unmounted, refused) since the last look
			delete(s.errs, CodeStickWrite)
			return
		}
		_ = dir.Close()
		return
	}
	if err != nil {
		return // not mounted (or refused): memory alone
	}
	// a usage write that a kill or a power cut ended left its temporary file: only that name's,
	// the folder is shared with the outage engine's state file (fault KF-0508); best effort
	_, _ = dir.SweepOf(usageName)
	usb, err := openRing(dir, s.ruleStick(0), USBGeometry())
	if err != nil {
		_ = dir.Close()
		s.errs[CodeStickWrite] = true
		return
	}
	s.usb, s.usbDir = usb, dir
	s.nextID = max(s.nextID, usb.lastID()+1)
	if err := s.mirror(); err != nil {
		s.detach(true)
		return
	}
	delete(s.errs, CodeStickWrite)
	s.noteStickRuns()
	s.takeUsage()
}

// mirror copies the rows in memory the stick lacks (brief SPD-1 R15, R16). A row is on the stick
// when the stick has its id with the same ts and engine. A row whose id is not above the
// stick's newest (this run began without the stick) gets the next id, in memory too, so that no
// id stands for two rows and the ids on the stick keep growing.
func (s *Store) mirror() error {
	rows := s.mem.all()
	if len(rows) == 0 {
		return nil
	}
	have, err := s.stickRowsFrom(rows[0].ID)
	if err != nil {
		return err
	}
	for i, row := range rows {
		if k, on := have[row.ID]; on && k == keyOf(row) {
			continue
		}
		if row.ID <= s.usb.lastID() {
			row.ID = s.nextID
			s.nextID++
			s.mem.setID(i, row.ID)
		}
		line, err := encodeLine(row)
		if err != nil {
			return err
		}
		if err := s.usb.add(row.ID, line); err != nil {
			return err
		}
	}
	return nil
}

// rowKey is what tells two rows of one id apart.
type rowKey struct {
	ts     int64
	engine string
}

func keyOf(r Row) rowKey { return rowKey{ts: r.TS, engine: r.Engine} }

// stickRowsFrom reads, once, the stick's rows from id first on.
func (s *Store) stickRowsFrom(first int64) (map[int64]rowKey, error) {
	rows, _, err := s.usb.rows(first-1, maxRows)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]rowKey, len(rows))
	for _, r := range rows {
		out[r.ID] = keyOf(r)
	}
	return out, nil
}

// takeUsage moves the counters to the stick: the stick's file plus what memory counted. A stick
// file that cannot be read is left as it is, and the counters stay in memory.
func (s *Store) takeUsage() {
	onStick, err := readUsage(s.usbDir, s.ruleStick(usageMaxBytes))
	if err != nil {
		s.errs[CodeStickUsage] = true
		return
	}
	delete(s.errs, CodeStickUsage)
	if s.usage.Format != "" {
		onStick.merge(s.usage, s.o.Clock.Wall(), s.period())
		if err := writeUsage(s.usbDir, s.ruleStick(usageMaxBytes), onStick); err != nil {
			s.errs[CodeStickWrite] = true
			return
		}
	}
	s.usage, s.usageAt = onStick, PlaceUSB
}
