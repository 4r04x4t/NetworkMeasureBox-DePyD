//go:build !router

package nmbdctl

import (
	"testing"

	"nmb/internal/bot/bottest"
	"nmb/internal/routerd"
	"nmb/internal/speed/runner"
	"nmb/internal/speedstore"
)

// The verb names are nmbd's.
func TestVerbNames(t *testing.T) {
	bottest.Equal(t, "verbs", []string{VerbResults, VerbOutages, VerbRun, VerbJob, VerbPaused, VerbBotSettings},
		[]string{speedstore.VerbResults, routerd.VerbOutages, runner.VerbRunEngine, runner.VerbJob, runner.VerbPaused, routerd.VerbBotSettings})
}
