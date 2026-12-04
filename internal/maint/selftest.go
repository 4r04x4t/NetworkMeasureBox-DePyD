//go:build !router

package maint

import (
	"context"
	"fmt"
	"io"
	"strconv"
)

// The self test (`nmbd --selftest`, package G6; Python nmb/selftest/live.py, its read-only
// groups): one line per check, "PASS", "WARN", "FAIL" or "SKIP", the check's name and a short
// detail of numbers and codes. It changes nothing. The guided scenarios of Python (cables moved
// by a person, USB tethering, PPPoE in a namespace) are not part of it.

// Verdicts of a check.
const (
	Pass = "PASS"
	Warn = "WARN"
	Fail = "FAIL"
	Skip = "SKIP"
	// MinFreePct is the free room under which a folder is a warning.
	MinFreePct = 10
	// MaxAuditAge is the age (s) over which the helper's audit is old.
	MaxAuditAge = 24 * 3600
)

// SelftestDeps are the self test's outside parts.
type SelftestDeps struct {
	// Daemon asks nmbd's status over the control socket.
	Daemon func(ctx context.Context) error
	// Status reads the maintenance helper's published status.
	Status func() (Status, error)
	Now    func() int64
}

// Line is one check's result.
type Line struct {
	Verdict string `json:"verdict"`
	Name    string `json:"name"`
	Detail  string `json:"detail"`
}

// Selftest runs the checks.
func Selftest(ctx context.Context, d SelftestDeps) []Line {
	var out []Line
	add := func(v, n, det string) { out = append(out, Line{v, n, det}) }
	if err := d.Daemon(ctx); err != nil {
		add(Fail, "daemon", "no_answer")
	} else {
		add(Pass, "daemon", "answers")
	}
	st, err := d.Status()
	if err != nil {
		add(Skip, "maintenance", "helper_status_missing")
		return out
	}
	if age := d.Now() - st.Checked; age > MaxAuditAge || age < 0 {
		add(Warn, "maintenance", "audit_age_s="+strconv.FormatInt(age, 10))
	} else {
		add(Pass, "maintenance", "audit_age_s="+strconv.FormatInt(age, 10))
	}
	for _, s := range st.Services {
		switch {
		case !s.Loaded:
			add(Skip, "service "+s.Unit, "not_installed")
		case s.Active == "active":
			add(Pass, "service "+s.Unit, s.Active)
		case s.Active == "failed":
			add(Fail, "service "+s.Unit, s.Active)
		default:
			add(Warn, "service "+s.Unit, s.Active)
		}
	}
	for _, dk := range st.Disks {
		add(diskVerdict(dk), "disk "+dk.Path, diskDetail(dk))
	}
	add(map[string]string{"yes": Pass, "no": Warn}[st.TimeSync]+orSkip(st.TimeSync), "time_sync", st.TimeSync)
	if st.DNS == "ok" {
		add(Pass, "dns", st.DNS)
	} else {
		add(Fail, "dns", st.DNS)
	}
	if n := len(st.Drivers.MissingFirmware); n > 0 {
		add(Warn, "firmware", "missing="+strconv.Itoa(n))
	} else {
		add(Pass, "firmware", "missing=0")
	}
	if n := len(st.Drivers.Unbound); n > 0 {
		add(Warn, "drivers", "devices_without_driver="+strconv.Itoa(n))
	} else {
		add(Pass, "drivers", "devices_without_driver=0")
	}
	return append(out, healLines(st.Heal)...)
}

// healLines are the self-heal's checks: each settings file and the last rollback of nmbd.
func healLines(h *Heal) []Line {
	if h == nil {
		return nil
	}
	var out []Line
	for _, s := range h.Settings {
		v := map[string]string{SetOK: Pass, SetMissing: Skip}[s.State]
		if v == "" {
			v = Fail
		}
		out = append(out, Line{v, "settings " + s.File, s.State})
	}
	switch h.Rollback {
	case RollDone:
		out = append(out, Line{Warn, "nmbd_rollback", h.Rollback})
	case RollFailed, RollNoPrevious:
		out = append(out, Line{Fail, "nmbd_rollback", h.Rollback})
	}
	return out
}

// diskVerdict: a read-only image is skipped (always full); a writable folder warns under
// MinFreePct.
func diskVerdict(dk Disk) string {
	switch {
	case dk.ReadOnly:
		return Skip
	case dk.FreePct < MinFreePct:
		return Warn
	}
	return Pass
}

func diskDetail(dk Disk) string {
	if dk.ReadOnly {
		return "read_only_image"
	}
	return fmt.Sprintf("free_pct=%d free_mib=%d", dk.FreePct, dk.FreeMiB)
}

func orSkip(v string) string {
	if v == "yes" || v == "no" {
		return ""
	}
	return Skip
}

// WriteReport prints the lines; the exit code is 1 when a check failed.
func WriteReport(w io.Writer, lines []Line) int {
	code := 0
	for _, l := range lines {
		_, _ = fmt.Fprintf(w, "%s %s %s\n", l.Verdict, l.Name, l.Detail)
		if l.Verdict == Fail {
			code = 1
		}
	}
	return code
}
