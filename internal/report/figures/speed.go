package figures

import (
	"nmb/internal/report/figures/dec"
	"nmb/internal/report/statuscode"
	"nmb/internal/speedstore"
)

// Compliance: without a guaranteed speed, NMB's rule of 80 % of the offered speed
// (metrics.py@ad3758c:575-584; REQ-CL-0176, owner question Q6).
const requiredOfferedPct = 80

// Sources of a shown ISP name or line type taken from the settings (the owner's declaration).
const (
	SourceSettings = "settings"
	statusOK       = "ok"
	statusSkipped  = "skipped_busy"
)

// placeholderISPNames are names Python treats as "not set" (metrics.py@ad3758c:540).
func placeholderISPName(n string) bool { return n == "Generic ISP" || n == "Unknown" }

// Shares of one direction of a test against the set speeds.
type Shares struct {
	OfOffered, OfGuaranteed Opt[dec.Fixed] // percent, 1 decimal
}

// Test is one speed test row of the window.
type Test struct {
	ID, TS         int64
	Status         string
	Class          statuscode.Result
	Scope          statuscode.Scope
	Down, Up       Opt[dec.Fixed] // Mbit/s; only for a completed test (REQ-CL-0440)
	DownShare      Shares
	UpShare        Shares
	ISPName        string // "" unknown
	ISPNameSource  string
	LineType       string // "" unknown
	LineTypeSource string
	Setup          SetupCodes
}

// DirSummary are the figures of one direction over the line's completed tests.
type DirSummary struct {
	Stats
	AvgShare, MinShare, MaxShare Shares
}

// SpeedSummary are the line's speed figures (LAN tests out, KF-0107).
type SpeedSummary struct {
	Total, Successful, Skipped int64
	Judged, Met                int64
	CompliancePct              Opt[dec.Fixed] // unknown when nothing was judged (REQ-CL-0127)
	Down, Up                   DirSummary
}

type speedAcc struct {
	down, up sample
}

func validSpeedRow(r speedstore.Row) bool {
	neg := func(v *int64) bool { return v != nil && *v < 0 }
	return !neg(r.DownBps) && !neg(r.UpBps)
}

// computeSpeed lists the tests and computes the summary.
func computeSpeed(in Inputs, rep *Report) {
	n := len(in.Speed)
	acc := speedAcc{down: sample{vals: make([]uint64, 0, n)}, up: sample{vals: make([]uint64, 0, n)}}
	rep.Tests = make([]Test, 0, n)
	s := &rep.Speed
	for _, r := range in.Speed {
		if r.TS < in.Start || r.TS > in.End {
			continue
		}
		if !validSpeedRow(r) {
			rep.Invalid++
			continue
		}
		t := buildTest(r, in)
		rep.Tests = append(rep.Tests, t)
		s.Total++
		switch {
		case r.Status == statusSkipped:
			s.Skipped++
		case r.Status == statusOK && t.Scope == statuscode.ScopeInternet:
			s.Successful++
			acc.addTest(r)
			judge(r, t, in.Contract, s)
		}
	}
	if s.Judged > 0 {
		s.CompliancePct = optFixed(dec.Ratio(dec.U64(s.Met), dec.U64(s.Judged), pct, placesShare))
	}
	s.Down = dirSummary(&acc.down, in.OfferedDown, in.GuaranteedDown)
	s.Up = dirSummary(&acc.up, in.OfferedUp, in.GuaranteedUp)
}

func (a *speedAcc) addTest(r speedstore.Row) {
	if r.DownBps != nil {
		a.down.add(dec.U64(*r.DownBps))
	}
	if r.UpBps != nil {
		a.up.add(dec.U64(*r.UpBps))
	}
}

// judge counts a completed line test against the required speed per measured direction
// (REQ-CL-0176, KF-0120). A Wi-Fi test (14) is not judged: it does not measure the line (owner
// question Q4, default).
func judge(r speedstore.Row, t Test, c statuscode.Contract, s *SpeedSummary) {
	if t.Class.Code == statuscode.WiFi {
		return
	}
	judged, met := false, true
	for _, d := range []struct {
		got        *int64
		guar, offr int64
	}{{r.DownBps, c.GuaranteedDown, c.OfferedDown}, {r.UpBps, c.GuaranteedUp, c.OfferedUp}} {
		if d.got == nil {
			continue
		}
		g := dec.U64(*d.got)
		switch {
		case d.guar > 0:
			judged, met = true, met && g >= dec.U64(d.guar)
		case d.offr > 0:
			judged, met = true, met && !mulLessU(g, pct, dec.U64(d.offr), requiredOfferedPct)
		}
	}
	if judged {
		s.Judged++
		if met {
			s.Met++
		}
	}
}

// buildTest gives one row's figures.
func buildTest(r speedstore.Row, in Inputs) Test {
	sc := statuscode.ScopeOf(r, in.IsLocal)
	t := Test{ID: r.ID, TS: r.TS, Status: r.Status, Class: statuscode.Classify(r, in.Contract, sc),
		Scope: sc, Setup: rowSetup(r)}
	if r.Status == statusOK {
		t.Down, t.DownShare = direction(r.DownBps, in.OfferedDown, in.GuaranteedDown, t.Scope)
		t.Up, t.UpShare = direction(r.UpBps, in.OfferedUp, in.GuaranteedUp, t.Scope)
	}
	t.ISPName, t.ISPNameSource = ispName(r, in.ISPName)
	t.LineType, t.LineTypeSource = lineType(r, in.LineType)
	return t
}

// direction is one measured direction in Mbit/s and its shares (none for a LAN test).
func direction(bps *int64, offered, guaranteed int64, sc statuscode.Scope) (Opt[dec.Fixed], Shares) {
	if bps == nil {
		return Opt[dec.Fixed]{}, Shares{}
	}
	v := dec.U64(*bps)
	var sh Shares
	if sc == statuscode.ScopeInternet {
		sh = Shares{OfOffered: share(v, 1, offered), OfGuaranteed: share(v, 1, guaranteed)}
	}
	return value(v, bpsPerMbps), sh
}

// share is sum/(n*speed) in percent, 1 decimal; unknown when the speed is not set.
func share(sum, n uint64, speed int64) Opt[dec.Fixed] {
	if speed <= 0 || n == 0 {
		return Opt[dec.Fixed]{}
	}
	den, ok := mulOK(n, dec.U64(speed))
	if !ok {
		return Opt[dec.Fixed]{}
	}
	return optFixed(dec.Ratio(sum, den, pct, placesShare))
}

// shareSum is share for a 128-bit sum.
func shareSum(s dec.Sum, n uint64, speed int64) Opt[dec.Fixed] {
	if speed <= 0 || n == 0 {
		return Opt[dec.Fixed]{}
	}
	den, ok := mulOK(n, dec.U64(speed))
	if !ok {
		return Opt[dec.Fixed]{}
	}
	return optFixed(dec.Ratio128(s.Hi, s.Lo, den, pct, placesShare))
}

// dirSummary: statistics and the shares of the exact mean, minimum and maximum (F-05 P15).
func dirSummary(s *sample, offered, guaranteed int64) DirSummary {
	d := DirSummary{Stats: s.stats(bpsPerMbps, shiftMbps)}
	n := uint64(len(s.vals))
	if n == 0 {
		return d
	}
	lo, hi := s.vals[0], s.vals[0]
	for _, v := range s.vals {
		lo, hi = min(lo, v), max(hi, v)
	}
	d.AvgShare = Shares{OfOffered: shareSum(s.sum, n, offered), OfGuaranteed: shareSum(s.sum, n, guaranteed)}
	d.MinShare = Shares{OfOffered: share(lo, 1, offered), OfGuaranteed: share(lo, 1, guaranteed)}
	d.MaxShare = Shares{OfOffered: share(hi, 1, offered), OfGuaranteed: share(hi, 1, guaranteed)}
	return d
}

// ispName: the settings' name when set, else what the row stored; nothing looked up (KF-0411).
func ispName(r speedstore.Row, configured string) (string, string) {
	if configured != "" && !placeholderISPName(configured) {
		return configured, SourceSettings
	}
	if r.ISPName == nil || *r.ISPName == "" {
		return "", ""
	}
	return *r.ISPName, deref(r.ISPNameSource)
}

// lineType: what the row stored; the settings' value only for a row without one, marked as the
// owner's declaration (KF-0032; no default "fiber").
func lineType(r speedstore.Row, configured string) (string, string) {
	if r.ConnectionType != nil && *r.ConnectionType != "" {
		return *r.ConnectionType, deref(r.ConnectionTypeSource)
	}
	if configured != "" {
		return configured, SourceSettings
	}
	return "", ""
}

func rowSetup(r speedstore.Row) SetupCodes {
	return SetupCodes{Mode: deref(r.BoxMode), Uplink: deref(r.UplinkKind), ISPPath: deref(r.ISPPath),
		Source: deref(r.SetupSource)}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
