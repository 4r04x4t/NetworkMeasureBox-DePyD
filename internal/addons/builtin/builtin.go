//go:build !router

// Package builtin holds the box's own theme packages (package P-09t): style only, generic names,
// no maker's name, logo or image. They are read with format.CheckBuiltIn, the same checks as an
// uploaded package but for the reserved ids, and can be chosen but not removed. The default
// look stays the built-in AMOLED black (store.BuiltIn).
package builtin

import (
	"embed"
	"fmt"

	"nmb/internal/addons/format"
)

//go:embed classic-router.nmbtheme gaming-router.nmbtheme
var files embed.FS

// Themes reads and checks the built-in packages, in the order of format.BuiltInIDs.
func Themes() ([]format.Theme, error) {
	var out []format.Theme
	for _, id := range format.BuiltInIDs() {
		b, err := files.ReadFile(id + ".nmbtheme")
		if err != nil {
			return nil, fmt.Errorf("builtin theme %s: %w", id, err)
		}
		r := format.CheckBuiltIn(b)
		if !r.Accepted() || r.Theme.ID != id {
			return nil, fmt.Errorf("builtin theme %s: refused (%d issues)", id, len(r.Issues))
		}
		out = append(out, r.Theme)
	}
	return out, nil
}
