package speedstore

import "nmb/internal/statefile"

// Check looks for the stick (brief SPD-1 R15, D7): at start, every minute and after a failed
// write the daemon calls it. A stick that came is opened, given the rows of the run folder it
// lacks and the counters of this boot; one that went is forgotten. It never fails: what cannot
// be done is an error code of Facts.
func (s *Store) Check() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.o.Stick == nil {
		return
	}
	dir, err := s.o.Stick()
	if s.usbDir != nil {
		if err != nil {
			s.detach() // gone (unmounted, refused) since the last look
			delete(s.errs, CodeStickWrite)
		} else {
			_ = dir.Close()
		}
		return
	}
	if err != nil {
		return // not mounted (or refused): the run folder alone
	}
	usb, err := openRing(dir, s.ruleStick(0), USBGeometry())
	if err != nil {
		_ = dir.Close()
		s.errs[CodeStickWrite] = true
		return
	}
	s.usb, s.usbDir = usb, dir
	if err := s.mirror(); err != nil {
		s.detach()
		return
	}
	delete(s.errs, CodeStickWrite)
	s.takeUsage()
}

// mirror copies the run folder's rows the stick lacks (brief SPD-1 R15, R16). A row is on the
// stick when the stick has its id with the same ts and engine. A row whose id the stick already
// uses for another row (this boot began without the stick) gets the stick's next id, and the run
// folder's ring is then written again with the new ids, so that no id stands for two rows.
func (s *Store) mirror() error {
	rows, _, err := s.ram.rows(0, maxRows)
	if err != nil {
		return err
	}
	renumbered := false
	for i, row := range rows {
		on, err := s.onStick(row)
		if err != nil {
			return err
		}
		if on {
			continue
		}
		if row.ID <= s.usb.lastID() {
			rows[i].ID, renumbered = s.usb.lastID()+1, true
		}
		line, err := encodeLine(rows[i])
		if err != nil {
			return err
		}
		if err := s.usb.add(rows[i].ID, line); err != nil {
			return err
		}
	}
	if renumbered {
		return s.rewriteRAM(rows)
	}
	return nil
}

// maxRows bounds one read of a whole ring (far above what 1 MiB of rows can hold).
const maxRows = 1 << 20

func (s *Store) onStick(row Row) (bool, error) {
	got, _, err := s.usb.rows(row.ID-1, 1)
	if err != nil {
		return false, err
	}
	return len(got) == 1 && got[0].ID == row.ID && got[0].TS == row.TS && got[0].Engine == row.Engine, nil
}

// rewriteRAM writes the run folder's ring again with rows (in id order).
func (s *Store) rewriteRAM(rows []Row) error {
	if err := s.ram.reset(); err != nil {
		s.errs[CodeRunWrite] = true
		return nil // the rows are on the stick; the run folder's copy is only short
	}
	for _, row := range rows {
		line, err := encodeLine(row)
		if err == nil {
			err = s.ram.add(row.ID, line)
		}
		if err != nil {
			s.errs[CodeRunWrite] = true
			return nil
		}
	}
	return nil
}

// takeUsage moves the counters to the stick: the stick's file plus this boot's (run folder)
// counters. A stick file that cannot be read is left as it is, and the counters stay in RAM.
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
	if err := s.o.Run.Remove(usageName); err != nil && statefile.ReasonOf(err) != statefile.ReasonMissing {
		s.errs[CodeRunWrite] = true
	}
	s.usage, s.usageAt = onStick, PlaceUSB
}
