package sqlite

// The owner's storage settings (package SETWEB): [storage] keep_days, min_free_mb and
// auto_cleanup of the box settings file, asked by the prune each time it runs.

// rawTables are the raw sample tables whose days keep_days sets (Python's keep_days was the
// raw data's age; summaries, events and results keep the spec's days).
func rawTables() []string { return []string{"ping_sample", "iface_stat", "wifi_sample"} }

// OwnerRetention is what the owner set; the zero value is the spec's retention.
type OwnerRetention struct {
	// KeepDays (1..3650) replaces the days of the raw sample tables; 0: the spec's days.
	KeepDays int
	// MinFreeBytes is kept free on the run file system: the size cap shrinks by it.
	MinFreeBytes int64
	// NoCleanup: auto_cleanup is off, nothing is deleted by age (the size cap still holds,
	// so the file never fills the file system).
	NoCleanup bool
}

func (s *Store) owner() OwnerRetention {
	if s.own == nil {
		return OwnerRetention{}
	}
	o := s.own()
	if o.KeepDays < 0 || o.KeepDays > 3650 {
		o.KeepDays = 0
	}
	o.MinFreeBytes = max(o.MinFreeBytes, 0)
	return o
}

// apply is the retention list with the owner's days for the raw tables.
func (o OwnerRetention) apply(list []retention) []retention {
	if o.KeepDays == 0 {
		return list
	}
	for i := range list {
		for _, t := range rawTables() {
			if list[i].table == t {
				list[i].days = o.KeepDays
			}
		}
	}
	return list
}
