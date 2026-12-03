//go:build !router

// Package gui holds the Web UI of the general build (package U-01-1; brief U-01 6.3): the files
// tools/webbuild made from web/general, compressed once at build time, with a content hash in
// every asset's name, embedded in the binary and never written to disk. The router build keeps
// its own set (internal/web/ui); both are read by the same loader.
package gui

import (
	"embed"

	"nmb/internal/web/ui"
)

//go:generate go run nmb/tools/webbuild -web ../../../web/general -out dist -class pc_pi -testdata ""

//go:embed dist
var dist embed.FS

// Load reads the embedded set; an error means a broken build.
func Load() (*ui.UI, error) { return ui.LoadFS(dist, "dist") }
