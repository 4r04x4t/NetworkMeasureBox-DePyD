//go:build !router

package fulld

import (
	"path/filepath"

	"nmb/internal/clock"
	"nmb/internal/routerd"
	"nmb/internal/statefile/kernrand"
	"nmb/internal/sysact"
	"nmb/internal/web/api/sysactions"
	"nmb/internal/web/server"
)

// sysactFolder is nmbd's request folder of the system actions (made at install, 0700).
const sysactFolder = "sysact"

// sysactArea registers the owner's system actions (package G1). nmbd writes the request file
// only; the root helper nmb-sysact-apply acts on its allow lists and publishes the results.
func (p Places) sysactArea(clk clock.Clock) area {
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		dir := filepath.Join(p.StateRoot, folderName, sysactFolder)
		a, err := sysactions.New(sysactions.Deps{
			Result:         func(action string) (sysact.Result, error) { return sysact.ReadResult(sysact.StateDir, action) },
			Helper:         helperAt(sysact.StateDir, "nmb-sysact-apply"),
			Write:          func(b []byte) error { return writeWant(dir, b) },
			Random:         kernrand.Read,
			Now:            clk.Wall,
			Audit:          gp.Audit,
			RebootRequired: func() bool { return rebootRequiredExists(rebootRequiredPath) },
			AutoReboot:     p.autoRebootView,
			SetAutoReboot:  p.saveAutoRebootConfig,
		})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}
