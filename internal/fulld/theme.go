//go:build !router

package fulld

import (
	"nmb/internal/addons"
	"nmb/internal/addons/builtin"
	"nmb/internal/addons/store"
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
		own, err := builtin.Themes()
		if err != nil {
			return err
		}
		st, err := store.New(store.Deps{Files: themeFiles{p}, Checker: store.SocketChecker{Path: AddonCheckSocket},
			Clock: clk, Keys: addons.Keys(), BuiltIns: own})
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
