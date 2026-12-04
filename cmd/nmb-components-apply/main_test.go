//go:build !router

package main

import (
	"testing"
	"time"

	"nmb/internal/components"
)

// The installer's two words make exactly the page's request; anything else is refused before Run.
func TestArgWant(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	b, err := argWant("install", "bot", now)
	if err != nil {
		t.Fatal(err)
	}
	w, err := components.ParseWant(b)
	if err != nil || w.Action != "install" || w.ID != "bot" || w.At != now.Unix() || len(w.RID) != 16 {
		t.Fatalf("want %+v, %v", w, err)
	}
	for _, bad := range [][2]string{{"install", "ookla"}, {"install", "../bot"}, {"run", "bot"}, {"refresh", "bot"}, {"install", ""}, {"install", "-bot"}} {
		if _, err := argWant(bad[0], bad[1], now); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestOutcomeExit(t *testing.T) {
	for o, want := range map[string]int{components.OutOK: exitOK, components.OutRefused: exitRefused, components.OutFailed: exitFailed, components.OutStale: exitFailed} {
		if got := outcomeExit(o); got != want {
			t.Errorf("%s: %d, want %d", o, got, want)
		}
	}
}
