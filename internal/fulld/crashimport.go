//go:build !router

package fulld

import (
	"io"
	"os"
	"strings"
	"syscall"
	"time"

	"nmb/internal/clock"
	"nmb/internal/maint"
	"nmb/internal/web/api/crashes"
)

// nmbd's side of the other services' crash traces (package LEFTOVERS-1 item 1): nmb-maint-apply
// reads the journal of maint.CrashUnits after a crash and leaves each trace, masked, as
// maint.CrashImportName(unit) in nmbd's folder; nmbd adds it to the crash list (masked again)
// under the service's name and removes the file, at start and every crashImportEvery (package
// GAPS-LAST: with nmb-crashscan.timer's 30 s a crash is in the list within a minute).

const crashImportEvery = 10 * time.Second

// crashImport takes the handed-over traces of dir into files.
type crashImport struct {
	dir   string
	files crashes.Files
	clk   clock.Clock
}

// run takes each unit's file once; a file larger than the bound is removed and not taken.
func (c crashImport) run() {
	root, err := os.OpenRoot(c.dir)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()
	for _, u := range maint.CrashUnits() {
		name := maint.CrashImportName(u)
		f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			continue
		}
		text, err := io.ReadAll(io.LimitReader(f, maint.CrashTraceMax+1))
		_ = f.Close()
		_ = root.Remove(name) // once, whatever its fate
		if err != nil || len(text) > maint.CrashTraceMax {
			continue
		}
		_ = noteCrash(c.files, crashes.Trace{Program: strings.TrimSuffix(u, ".service"), Found: c.clk.Wall().Unix(), Text: text})
	}
}

// start looks now and once a minute.
func (c crashImport) start() {
	go func() {
		c.run()
		t := c.clk.NewTicker(crashImportEvery)
		for range t.C() {
			c.run()
		}
	}()
}
