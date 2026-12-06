package runner

import (
	"testing"
)

// SETUPCOL: a run in each mode stores the mode code, the link's kind and path, and "recorded".
func TestRunStoresSetupOfEachMode(t *testing.T) {
	for _, mode := range []string{"standalone", "mode_a", "mode_b"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			f.mu.Lock()
			f.setup = func(string) Setup { return Setup{BoxMode: mode, UplinkKind: "ethernet", ISPPath: "behind_router"} }
			f.mu.Unlock()
			if v := f.person(); len(v.Rows) != 1 {
				t.Fatalf("job %+v", v)
			}
			r := f.rows()[0]
			if str(r.BoxMode) != mode || str(r.UplinkKind) != "ethernet" || str(r.ISPPath) != "behind_router" ||
				str(r.SetupSource) != setupRecorded {
				t.Errorf("row setup %v %v %v %v", str(r.BoxMode), str(r.UplinkKind), str(r.ISPPath), str(r.SetupSource))
			}
		})
	}
}

// SETUPCOL: a mode switch during the job keeps the start's mode and marks the row "changed".
func TestRunMarksModeChange(t *testing.T) {
	f := newFixture(t)
	calls := 0
	f.mu.Lock()
	f.setup = func(string) Setup {
		calls++
		if calls == 1 {
			return Setup{BoxMode: "standalone"}
		}
		return Setup{BoxMode: "mode_a"}
	}
	f.mu.Unlock()
	f.person()
	r := f.rows()[0]
	if str(r.BoxMode) != "standalone" || str(r.SetupSource) != setupChanged || r.UplinkKind != nil {
		t.Errorf("row setup %v %v", str(r.BoxMode), str(r.SetupSource))
	}
}

// SETUPCOL: a reader that knows no mode leaves every setup column NULL.
func TestRunWithoutModeLeavesSetupNull(t *testing.T) {
	f := newFixture(t)
	f.person()
	checkNulls(t, f.rows()[0])
}
