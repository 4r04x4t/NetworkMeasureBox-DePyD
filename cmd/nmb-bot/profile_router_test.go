//go:build router

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nmb/internal/bot/bottest"
	"nmb/internal/bot/drop"
	"nmb/internal/statefile"
)

// nmbdProfile is the source of nmbd's router profile, which names the same places and ids.
func nmbdProfile(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile("../nmbd/profile_router.go")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(string(src)), " ")
}

// Brief D2, D3, 5.8: the profile's constants: the root-owned files in nmbd's settings folder,
// user nmbbot 373 with the one extra group 372, nmbd's run folder as nmbd's own profile has it,
// and the limits.
func TestRouterProfileConstants(t *testing.T) {
	nmbd := nmbdProfile(t)
	for _, line := range []string{
		`routerConfFolder = "` + confFolder + `"`,
		`routerRunRoot = "` + runRoot + `"`,
		`routerRunName = "` + runName + `"`,
		"routerUID = 372",
		"routerNMBGID = 372",
		"const routerBotUID = 373",
		"routerBotUID: routerd.BotComponent",
	} {
		if !strings.Contains(nmbd, line) {
			t.Errorf("nmbd's profile does not say %s", line)
		}
	}
	bottest.Equal(t, "the secret's folder", filepath.Dir(secretPath), confFolder)
	bottest.Equal(t, "the roots file's folder", filepath.Dir(rootsPath), confFolder)
	bottest.Equal(t, "the files' names", []string{filepath.Base(secretPath), filepath.Base(rootsPath)}, []string{"bot-secret", "bot-roots.pem"})
	bottest.Equal(t, "root's ids", []int{rootUID, rootGID}, []int{0, 0})
	bottest.Equal(t, "the ids", []int{botUID, botGID, nmbUID, nmbGID}, []int{373, 373, 372, 372})
	f := runFolder()
	bottest.Equal(t, "nmbd's folder", f.Rule, statefile.DirRule{UID: 372, GID: 372, Mode: 0o750})
	bottest.Equal(t, "the run root", f.RootRule, statefile.DirRule{UID: 0, GID: statefile.AnyGroup, Mode: 0o755})
	bottest.Equal(t, "the limits", []any{maxProcs, memoryLimitB, gcPercent, oomScoreAdj}, []any{1, 3 << 20, 50, "900"})
	p := secretPlace()
	bottest.Equal(t, "the secret's place", []any{p.Path, p.Owner.UID, p.Owner.GID}, []any{secretPath, uint32(0), uint32(0)})
}

// notRoot is a system that is not root.
type notRoot struct{ drop.Sys }

func (notRoot) Geteuid() int { return 1000 }

// B-R13: a lock that cannot drop gives no proof, and its guard refuses every dial. (The test
// is not root: the real drop is refused before any call, and the filter is not installed.)
func TestLockRefusedLeavesNoWayToDial(t *testing.T) {
	l := &lock{sys: notRoot{}}
	if err := l.Lock(); !errors.Is(err, errLock) {
		t.Fatalf("a lock that is not root: %v", err)
	}
	if l.Check() == nil {
		t.Fatal("the guard passes without a lock")
	}
	if (&lock{sys: notRoot{}}).Check() == nil {
		t.Fatal("the guard of a fresh lock passes")
	}
}
