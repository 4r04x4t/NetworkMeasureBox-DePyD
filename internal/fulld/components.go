//go:build !router

package fulld

import (
	"os"
	"path/filepath"

	"nmb/internal/clock"
	"nmb/internal/components"
	"nmb/internal/routerd"
	"nmb/internal/statefile/kernrand"
	"nmb/internal/web/api/compweb"
	"nmb/internal/web/server"
)

// componentsFolder is nmbd's request folder of the optional parts (made at install, 0700).
const componentsFolder = "components"

// componentsArea registers the optional parts page (package COMP). nmbd writes the request file
// only; the root helper nmb-components-apply acts on the fixed catalog and publishes the states.
func (p Places) componentsArea(clk clock.Clock) area {
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		dir := filepath.Join(p.StateRoot, folderName, componentsFolder)
		a, err := compweb.New(compweb.Deps{
			Report: func() (components.Report, error) { return components.ReadReport("/") },
			Helper: func() bool { fi, err := os.Stat(components.StateDir); return err == nil && fi.IsDir() },
			Write:  func(b []byte) error { return writeWant(dir, b) },
			Random: kernrand.Read, Now: clk.Wall, Audit: gp.Audit})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}
