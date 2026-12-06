package export

import (
	"strings"
	"sync/atomic"
	"time"
)

// The local time columns (owner 2026-12-06): every CSV keeps its UTC columns and appends the
// same time readable in the box's own zone, "2026-12-06 16:42:05", and the zone's name
// ("Europe/Budapest"; the abbreviation such as "CET" when the system names no zone).

// localLayout is the readable local time.
const localLayout = "2006-01-02 15:04:05"

// Zone is the box's zone and its name ("" : the abbreviation of each time).
type Zone struct {
	Loc  *time.Location
	Name string
}

// zone is the box's zone of the local columns (UseZone); unset: the process's local zone, named
// by its abbreviation.
var zone atomic.Pointer[Zone]

// UseZone sets the zone of the local columns (the daemon's composition root reads the system's).
func UseZone(z Zone) {
	if z.Loc == nil {
		z.Loc = time.Local
	}
	zone.Store(&z)
}

// localZone is the zone in use.
func localZone() Zone {
	if z := zone.Load(); z != nil {
		return *z
	}
	return Zone{Loc: time.Local}
}

// ValidZoneName: an IANA-style name (letters, digits, "/_+-"), no path tricks, at most 63 bytes.
func ValidZoneName(s string) bool {
	if s == "" || len(s) > 63 || s[0] == '/' || strings.Contains(s, "..") || strings.Contains(s, "//") {
		return false
	}
	for _, c := range s {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("/_+-", c)
		if !ok {
			return false
		}
	}
	return true
}

// localCells writes the local time of ms and the zone's name; a time with no ISO form is empty.
func localCells(w *Writer, ms *int64) {
	if ms == nil || *ms < minISOMs || *ms > maxISOMs {
		w.Number(Num{})
		w.Text("")
		return
	}
	w.Number(localTime(*ms))
	w.Text(zoneName(*ms))
}

// localTime is ms in the box's zone (empty when it has no ISO form); it does not allocate.
func localTime(ms int64) Num {
	var n Num
	if ms < minISOMs || ms > maxISOMs {
		return n
	}
	n.n = len(time.UnixMilli(ms).In(localZone().Loc).AppendFormat(n.buf[:0], localLayout))
	return n
}

// zoneName is the zone's name, else its abbreviation at ms.
func zoneName(ms int64) string {
	z := localZone()
	if z.Name != "" {
		return z.Name
	}
	abbr, _ := time.UnixMilli(ms).In(z.Loc).Zone()
	return abbr
}
