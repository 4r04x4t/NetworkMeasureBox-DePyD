// Package app holds the planted call sites of loglint's test (parsed, never built).
package app

import (
	"fmt"
	"log"
	"log/slog"
	"net/http"

	obslog "nmb/internal/obs/log"
)

const eventOwn = "own_event"

const eventBad = "Bad-Event"

func calls(l *obslog.Logger, w http.ResponseWriter, v struct{ A int }, name string) {
	l.Info("good_event", "fine", obslog.Int("n", 1))
	l.Info(eventOwn, "a constant of this package")
	l.Info(obslog.EventShared, "a constant of the log package")
	l.Info("event_"+name, "not a constant")                         // finding: event
	l.Info(eventBad, "a constant outside the grammar")              // finding: event
	l.Info("x", "too short")                                        // finding: event
	l.Info("reserved", "a reserved key", obslog.Int("repeated", 2)) // finding: reserved
	l.Info("secret", "a listed name", obslog.Str("password", name)) // finding: name
	l.Info("dump", fmt.Sprintf("%+v", v))                           // finding: struct-msg
	l.Info("dump2", fmt.Sprint(v))                                  // finding: struct-msg
	l.Info("fine_format", fmt.Sprintf("%d items", v.A))
	l.Error("failed", "with err", nil)
	log.Printf("plain %d", 1) // finding: std-logger
	slog.Info("plain")        // finding: std-logger
	_ = log.New(nil, "", 0)
	http.Error(w, "not a logger call", 500)
	other{}.Info(name, "another type") //loglint:ignore other is not a Logger
}

type other struct{}

func (other) Info(a, b string) {}

// passThrough is a Scrubber outside C-04: finding scrubber.
type passThrough struct{}

func (passThrough) Scrub(dst, src []byte) []byte { return append(dst, src...) }

func (passThrough) RefusedName(name string) bool { return false }
