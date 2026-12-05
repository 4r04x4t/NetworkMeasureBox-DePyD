//go:build !router

package fulld

import (
	"os"
	"path/filepath"

	"nmb/internal/clock"
	"nmb/internal/remote"
	"nmb/internal/routerd"
	"nmb/internal/statefile/kernrand"
	"nmb/internal/web/api/shellsw"
	"nmb/internal/web/server"
)

// remoteFolder is nmbd's request folder of the remote shell switch (made at install, 0700).
const remoteFolder = "remote"

// shellArea registers the owner's remote shell switch (brief P-16). nmbd writes the request
// file only; the root helper nmb-remote-apply decides and publishes the state.
func (p Places) shellArea(clk clock.Clock) area {
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		dir := filepath.Join(p.StateRoot, folderName, remoteFolder)
		a, err := shellsw.New(shellsw.Deps{
			Status: func() (remote.Status, error) { return remote.ReadStatus(remote.StatusFile()) },
			Write:  func(b []byte) error { return writeWant(dir, b) },
			Random: kernrand.Read, Now: clk.Wall, Audit: gp.Audit})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}

// writeWant replaces the request file atomically inside nmbd's own folder.
func writeWant(dir string, b []byte) error { return writeIn(dir, "want", b) }

// writeIn replaces the file name in dir atomically, mode 0600, without leaving dir.
func writeIn(dir, name string, b []byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	tmp := name + ".tmp"
	_ = root.Remove(tmp)
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return root.Rename(tmp, name)
}
