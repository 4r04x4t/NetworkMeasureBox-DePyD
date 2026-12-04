//go:build !router

package fulld

import (
	"path/filepath"
	"testing"

	"nmb/internal/maint"
)

// Every unit whose crash trace the maintenance helper reads (maint.CrashUnits) starts that
// helper on its failure, so a crash is reported at once and not only at the next hourly run
// (package RELGATE item 5).
func TestCrashUnitsStartMaintOnFailure(t *testing.T) {
	for _, u := range maint.CrashUnits() {
		found := false
		for _, k := range readUnit(t, filepath.Join(packagingDir, "systemd", u)) {
			if k.section == "Unit" && k.key == "OnFailure" && k.value == "nmb-maint.service" {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: no OnFailure=nmb-maint.service in [Unit]", u)
		}
	}
}
