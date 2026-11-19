package timing

import (
	"errors"
	"fmt"
	"time"
)

// recordLayout is the stored and exchanged time form (F-04c 3.1 point 2): RFC 3339 in UTC with
// three fraction digits and Z.
const recordLayout = "2006-01-02T15:04:05.000Z"

// recordTextMax bounds the text ParseRecord accepts (the longest RFC 3339 form with nanoseconds
// and an offset is 35 bytes).
const recordTextMax = 40

// ErrNoZone is returned for a time text without a zone (REQ-RM-1154).
var ErrNoZone = errors.New("timing: a record time without a zone")

// UTCms is t as UTC milliseconds since 1970, truncated to the millisecond.
func UTCms(t time.Time) int64 { return t.UnixMilli() }

// FormatRecord gives the record form of UTC milliseconds, for example 2026-11-11T12:00:00.000Z.
func FormatRecord(ms int64) string { return time.UnixMilli(ms).UTC().Format(recordLayout) }

// ParseRecord reads an RFC 3339 time with Z or a numeric offset and gives UTC milliseconds
// (truncated as UTCms). A time without a zone is refused with ErrNoZone.
func ParseRecord(text string) (int64, error) {
	if len(text) > recordTextMax {
		return 0, fmt.Errorf("timing: record time of %d bytes, at most %d", len(text), recordTextMax)
	}
	t, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		if _, lerr := time.Parse("2006-01-02T15:04:05.999999999", text); lerr == nil {
			return 0, ErrNoZone
		}
		return 0, fmt.Errorf("timing: record time %q: %w", text, err)
	}
	return UTCms(t), nil
}
