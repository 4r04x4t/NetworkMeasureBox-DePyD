package figures

import "slices"

// SetupGapMs is the limit below which a gap or an unknown setup is absorbed into the setup around it
// (SETUP_GAP_MS, roadmap 4.29; REQ-RM-0207, KF-0041).
const SetupGapMs = 120_000

// setupPeriods clips the periods to the window, drops short unknown ones and joins neighbours
// of the same setup whose gap is under SetupGapMs. changed is true for more than one setup.
func setupPeriods(in []SetupPeriod, w Window) (out []SetupPeriod, changed bool) {
	ps := make([]SetupPeriod, 0, len(in))
	for _, p := range in {
		p.Start, p.End = max(p.Start, w.Start), min(p.End, w.End)
		if p.End <= p.Start || (p.SetupCodes == SetupCodes{} && p.End-p.Start < SetupGapMs) {
			continue
		}
		ps = append(ps, p)
	}
	slices.SortStableFunc(ps, func(a, b SetupPeriod) int { return cmpInt(a.Start, b.Start) })
	for _, p := range ps {
		last := len(out) - 1
		if last >= 0 && out[last].SetupCodes == p.SetupCodes && p.Start-out[last].End < SetupGapMs {
			out[last].End = max(out[last].End, p.End)
			continue
		}
		out = append(out, p)
	}
	for i := 1; i < len(out); i++ {
		if out[i].SetupCodes != out[0].SetupCodes {
			changed = true
		}
	}
	return out, changed
}
