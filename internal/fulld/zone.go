//go:build !router

package fulld

import (
	"os"
	"strings"
	"time"

	"nmb/internal/export"
)

// The zone of the CSVs' local time columns (owner 2026-12-06): the process's local zone, named
// by TZ, the /etc/localtime link or /etc/timezone; an unnamed zone is written by its abbreviation.

// useSystemZone hands the box's zone to the exports.
func useSystemZone() { export.UseZone(systemZone(os.Getenv, os.Readlink, os.ReadFile)) }

// systemZone reads the zone's name; a name that is not a plain IANA name is not used.
func systemZone(getenv func(string) string, readlink func(string) (string, error), readFile func(string) ([]byte, error)) export.Zone {
	z := export.Zone{Loc: time.Local}
	if tz := strings.TrimPrefix(getenv("TZ"), ":"); export.ValidZoneName(tz) {
		z.Name = tz
		return z
	}
	const marker = "zoneinfo/"
	if target, err := readlink("/etc/localtime"); err == nil {
		if i := strings.LastIndex(target, marker); i >= 0 && export.ValidZoneName(target[i+len(marker):]) {
			z.Name = target[i+len(marker):]
			return z
		}
	}
	if b, err := readFile("/etc/timezone"); err == nil && len(b) < 64 {
		if name := strings.TrimSpace(string(b)); export.ValidZoneName(name) {
			z.Name = name
		}
	}
	return z
}
