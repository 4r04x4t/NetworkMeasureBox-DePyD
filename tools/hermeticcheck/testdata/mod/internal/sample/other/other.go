// Package other is analysis test data: functions another package's initialisation calls.
package other

import (
	"os"
	"strings"
)

// Marked may be called from package initialisation.
//
//nmb:initsafe
func Marked() string { return strings.ToUpper("x") }

// Unmarked is not marked.
func Unmarked() string { return "y" }

// MarkedBad is marked but does I/O.
//
//nmb:initsafe
func MarkedBad() string {
	h, _ := os.Hostname() // want:init
	return h
}
