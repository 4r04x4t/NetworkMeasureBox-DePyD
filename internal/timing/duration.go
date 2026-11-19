package timing

import (
	"time"

	"nmb/internal/clock"
)

// The duration_source values of F-04b 3.4.
const (
	SourceMono          = "mono"
	SourceBoottime      = "boottime"
	SourceWallSynced    = "wall_synced"
	SourceWallUncertain = "wall_uncertain"
)

// Span is what is known of one end of a stored duration. Every member is optional: a zero Mono,
// BootKnown false or a zero Wall means "not known". Synced is P-10's ClockSync() at that end;
// NoStepBetween is read on the end only: no clock_step of ClockSteps() since the start.
type Span struct {
	Mono          clock.Mono
	Boot          clock.BootStamp
	BootKnown     bool
	Wall          time.Time
	Synced        bool
	NoStepBetween bool
}

// StoredDuration chooses the clock of a stored duration_ms and its source (F-04b 3.3 point 1,
// 3.4; F-04d 4.9.5 Rules): Mono when both ends have one of one source; else the boot stamps of one
// boot; else, only across a reboot, the wall stamps, wall_synced when both ends were synchronised
// and no step came between, else wall_uncertain. An end that is not after the start on the chosen
// clock gives ok false: never a negative or zero duration.
func StoredDuration(start, end Span) (ms int64, source string, ok bool) {
	if sameMonoSource(start.Mono, end.Mono) {
		d := end.Mono.Sub(start.Mono)
		return positive(d, SourceMono)
	}
	if !start.BootKnown || !end.BootKnown {
		return 0, "", false
	}
	if start.Boot.Boot == end.Boot.Boot {
		d, known := clock.Age(start.Boot, end.Boot)
		if !known {
			return 0, "", false
		}
		return positive(d, SourceBoottime)
	}
	if start.Wall.IsZero() || end.Wall.IsZero() {
		return 0, "", false
	}
	src := SourceWallUncertain
	if start.Synced && end.Synced && end.NoStepBetween {
		src = SourceWallSynced
	}
	return positive(end.Wall.Sub(start.Wall), src)
}

func positive(d time.Duration, source string) (int64, string, bool) {
	if d <= 0 {
		return 0, "", false
	}
	return d.Milliseconds(), source, true
}

// sameMonoSource reports whether a and b are non-zero Monos of one source; Monos of two sources
// are neither before, after nor equal to each other.
func sameMonoSource(a, b clock.Mono) bool {
	if a.IsZero() || b.IsZero() {
		return false
	}
	return a == b || a.Before(b) || a.After(b)
}
