//go:build !router

package fulld

import (
	"io"
	"os"
	"path/filepath"

	"nmb/internal/addons"
	"nmb/internal/addons/format"
	"nmb/internal/addons/store"
	"nmb/internal/addons/termcolor"
	"nmb/internal/clock"
	"nmb/internal/routerd"
	"nmb/internal/statefile"
	"nmb/internal/web/api/theme"
	"nmb/internal/web/server"
)

// Theme add-ons (package P-09s): the store file in nmbd's state folder, the checker started by
// nmb-addon-check.socket (nmbd has no fork or exec under its filter).
const (
	themeFile        = "addon-themes.json"
	AddonCheckSocket = "/run/nmb-addon-check/check.sock"
)

// themeFiles is the store's one file through the checked state folder.
type themeFiles struct{ p Places }

func (f themeFiles) Read() ([]byte, error) {
	dir, err := f.p.openState()
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	r := f.p.fileRule()
	r.MaxBytes = store.MaxStateFileSize
	b, err := dir.Read(themeFile, r)
	if statefile.ReasonOf(err) == statefile.ReasonMissing {
		return nil, nil
	}
	return b, err
}

func (f themeFiles) Write(b []byte) error {
	dir, err := f.p.openState()
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	r := f.p.fileRule()
	r.MaxBytes = store.MaxStateFileSize
	return dir.WriteAtomic(themeFile, b, r)
}

// themeArea registers theme.* (owner only).
func (p Places) themeArea(clk clock.Clock) area {
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		st, err := store.New(store.Deps{Files: themeFiles{p}, Checker: store.SocketChecker{Path: AddonCheckSocket, Clock: clk},
			Clock: clk, Keys: addons.Keys(), Shipped: p.shippedThemes()})
		if err != nil {
			return err
		}
		a, err := theme.New(st, gp.Audit)
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}

// shippedThemes reads <lib>/addons/theme (package ADDONS-FIX); nil when the places name no
// shipped root (tests).
func (p Places) shippedThemes() func() ([]addons.Shipped, error) {
	if p.AddonsRoot == "" {
		return nil
	}
	dir := filepath.Join(p.AddonsRoot, addons.ThemeFolder)
	return func() ([]addons.Shipped, error) { return addons.ReadShipped(dir, format.PackageLimit, format.SigSize) }
}

// shippedRoot is <lib>/addons of this machine (the ostree mark picks /usr/local/lib).
func shippedRoot() string {
	return addons.ShippedRoot(func(p string) bool { _, err := os.Lstat(p); return err == nil })
}

// colourStatus is stdout of nmbd --status with the user's CLI colour scheme (package
// ADDONS-FIX): never for JSON; plain unless termcolor.Decide finds a usable scheme.
func colourStatus(asJSON bool, stdout, stderr io.Writer) io.Writer {
	if asJSON {
		return stdout
	}
	p := termcolor.Decide(termcolor.System(), stdout, stderr)
	if p.Plain() {
		return stdout
	}
	return termcolor.StatusOut{To: stdout, P: p}
}
