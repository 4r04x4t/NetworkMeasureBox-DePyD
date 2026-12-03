//go:build !router

package speedconf

import (
	"io"

	"nmb/internal/statefile"
)

// The general build's settings list (package SETTINGS-ALL): root's nmb.conf as text, through the
// same checked open as every read of this package (openConf: folder and file by descriptor, the
// owner, not writable by others, one link, at most 1 MiB), and the names of the keys the general
// build reads from it. Nothing here writes; the router build links none of it.

// ReadRaw is root's file as it is now: its bytes and state StateOK, or nil with the state and
// the statefile reason of a missing or unreadable file.
func ReadRaw(src Source) ([]byte, State, string) {
	f, state, reason := openConf(src)
	if f == nil || state != StateOK {
		return nil, state, reason
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil || len(data) > maxFileBytes {
		return nil, StateUnreadable, string(statefile.ReasonIO)
	}
	return data, StateOK, ""
}

// GeneralReadKeys are the keys of nmb.conf the general build reads: the speed reader's keys (its
// generated rows), [web] enabled (the port's switch) and [web] trusted_interfaces
// (TrustedInterfaces) and [telegram] summary_hour and daily_report (read by nmb-bot at its start; packages
// S-11h, B11). [telegram] enabled is read by the dialect but used only by the router's bot, which
// the general build does not run, so it is not listed.
func GeneralReadKeys() []string {
	rows := keyRows()
	out := make([]string, 0, len(rows)+4)
	for i := range rows {
		out = append(out, rows[i].Name)
	}
	return append(out, webSection+"."+webKey, webSection+"."+trustedKey, SummaryHourKey, DailyReportKey)
}

// SummaryHourKey is the general build's bot's summary hour (spec/config/keys.json).
const SummaryHourKey = "telegram.summary_hour"

// DailyReportKey switches the general build's bot's daily SLA dossier (package B11).
const DailyReportKey = "telegram.daily_report"
