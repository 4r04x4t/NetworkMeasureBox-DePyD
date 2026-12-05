//go:build !router

package fulld

import (
	"errors"
	"path/filepath"
	"runtime/debug"
	"testing"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed/ookla"
)

// M-10 T-M10-01/-03: Ookla is in the general set, and with no native acceptance record (a
// Python ookla_terms_accepted = true included) Make refuses with ErrUnavailable (no install
// record either; LOGFIX 7b checks the install first): nothing
// of Ookla's starts; its bounds come from the engine package.
func TestEngineSetOoklaNeedsAcceptance(t *testing.T) {
	rd := speedRun(func() (*debug.BuildInfo, bool) { return nil, false }, StateOpener{}, nil)
	var found bool
	for _, m := range rd.General.Engines {
		if m.Code != ookla.Code {
			continue
		}
		found = true
		st := speedconf.Read(speedconf.Source{Folder: filepath.Join(t.TempDir(), "none")})
		if e, err := m.Make(st); e != nil || !errors.Is(err, ookla.ErrUnavailable) || m.Version != ookla.EngineVersion {
			t.Fatalf("ookla maker %v %v", e, err)
		}
		if d, o := m.Bounds(st); d != ookla.RunBound() || o != ookla.Overshoot() {
			t.Fatalf("ookla bounds %v %d", d, o)
		}
	}
	if !found {
		t.Fatal("ookla not in the general set")
	}
}
