package app

import obslog "nmb/internal/obs/log"

type testScrubber struct{}

func (testScrubber) Scrub(dst, src []byte) []byte { return dst }
func (testScrubber) RefusedName(string) bool      { return false }

func planted(l *obslog.Logger, n string) { l.Info("event_"+n, "a test's own call") }
