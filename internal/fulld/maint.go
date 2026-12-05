//go:build !router

package fulld

import (
	"path/filepath"

	"nmb/internal/clock"
	"nmb/internal/maint"
	"nmb/internal/routerd"
	"nmb/internal/statefile/kernrand"
	"nmb/internal/web/api/maintenance"
	"nmb/internal/web/server"
)

// maintFolder is nmbd's request folder of the maintenance helper (made at install, 0700).
const maintFolder = "maint"

// maintArea registers the maintenance page's routes (package G6). nmbd writes the request file
// only; the root helper nmb-maint-apply acts and publishes the status.
func (p Places) maintArea(clk clock.Clock) area {
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		dir := filepath.Join(p.StateRoot, folderName, maintFolder)
		d := maintenance.Deps{
			Status: func() (maint.Status, error) { return maint.ReadStatus(maint.StatusFile()) },
			Write:  func(b []byte) error { return writeWant(dir, b) },
			Random: kernrand.Read, Now: clk.Wall, Audit: gp.Audit}
		if p.rl != nil {
			d.Mode = maintMode{p.rl} // without the collector area: every start is refused
		}
		a, err := maintenance.New(d)
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}
