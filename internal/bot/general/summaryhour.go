//go:build !router

package general

import (
	"strconv"

	"nmb/internal/config/ini"
	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/config/value"
)

// ReadSummaryHour reads [telegram] summary_hour of root's nmb.conf (spec/config/keys.json
// telegram.summary_hour; package S-11h) through speedconf's checked open and the key table's
// check: the hour 0..23, else DefaultSummaryHour. The settings list shows the same value
// (speedconf.GeneralReadKeys). source is "file", "default" or "invalid".
func ReadSummaryHour(src speedconf.Source) (hour int, source string) {
	key, ok := schema.Load().Lookup(speedconf.SummaryHourKey)
	if !ok {
		return DefaultSummaryHour, speedconf.SourceDefault
	}
	raw, state, _ := speedconf.ReadRaw(src)
	if state != speedconf.StateOK {
		return DefaultSummaryHour, speedconf.SourceDefault
	}
	opt, found := ini.Parse(raw).Get(key.Section, key.Key)
	if !found {
		return DefaultSummaryHour, speedconf.SourceDefault
	}
	res := value.Check(key, opt.Value)
	if !res.OK {
		return DefaultSummaryHour, sourceInvalid
	}
	h, err := strconv.Atoi(res.Text)
	if err != nil || h < 0 || h > 23 {
		return DefaultSummaryHour, sourceInvalid
	}
	return h, speedconf.SourceFile
}

// sourceInvalid: the file held a value the key's type refuses.
const sourceInvalid = "invalid"

// ReadDailyReport reads [telegram] daily_report of root's nmb.conf (package B11) the same way:
// true only when the file sets a valid true; source as ReadSummaryHour's.
func ReadDailyReport(src speedconf.Source) (on bool, source string) {
	key, ok := schema.Load().Lookup(speedconf.DailyReportKey)
	if !ok {
		return false, speedconf.SourceDefault
	}
	raw, state, _ := speedconf.ReadRaw(src)
	if state != speedconf.StateOK {
		return false, speedconf.SourceDefault
	}
	opt, found := ini.Parse(raw).Get(key.Section, key.Key)
	if !found {
		return false, speedconf.SourceDefault
	}
	res := value.Check(key, opt.Value)
	if !res.OK {
		return false, sourceInvalid
	}
	return res.Text == "true", speedconf.SourceFile
}
