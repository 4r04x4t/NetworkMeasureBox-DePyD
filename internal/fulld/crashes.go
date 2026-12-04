//go:build !router

package fulld

import (
	"encoding/json"
	"path/filepath"
	"runtime/debug"

	"nmb/internal/clock"
	"nmb/internal/redact"
	"nmb/internal/routerd"
	"nmb/internal/statefile"
	"nmb/internal/web/api/crashes"
	"nmb/internal/web/server"
)

// The crash reports (package RESET): at its start nmbd adds the run before's trace, which
// routerd kept as lastcrash.txt in the run folder (crashfile.go), to a bounded list in its state
// folder, masked (log profile) before it is written; the web area lists and clears it.

const (
	crashListFile = "crashes.json"
	lastCrashFile = "lastcrash.txt"
	crashTraceMax = 16 << 10 // routerd's crashMaxBytes
	crashProgram  = "nmbd"
)

// crashFiles is crashes.Files over the state folder.
type crashFiles struct{ p Places }

func (c crashFiles) rule() statefile.FileRule {
	r := c.p.fileRule()
	r.MaxBytes = crashes.MaxFile
	return r
}

func (c crashFiles) Read() ([]byte, error) {
	var out []byte
	err := storedFiles{c.p}.with(func(d *statefile.Dir) error {
		b, err := d.Read(crashListFile, c.rule())
		if statefile.ReasonOf(err) == statefile.ReasonMissing {
			return nil
		}
		out = b
		return err
	})
	return out, err
}

func (c crashFiles) Write(b []byte) error {
	return storedFiles{c.p}.with(func(d *statefile.Dir) error { return d.WriteAtomic(crashListFile, b, c.rule()) })
}

func (c crashFiles) Remove() error { return storedFiles{c.p}.Remove(crashListFile) }

// lastCrash is the run folder's kept trace; nothing when there is none or it cannot be read.
func (p Places) lastCrash() []byte {
	f := p.Folder()
	root, err := statefile.OpenRoot("RUN", f.Root, f.RootRule)
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }()
	dir, err := root.Sub(f.Name, f.Rule)
	if err != nil {
		return nil
	}
	defer func() { _ = dir.Close() }()
	r := p.fileRule()
	r.MaxBytes = crashTraceMax
	b, err := dir.Read(lastCrashFile, r)
	if err != nil {
		return nil
	}
	return b
}

// scrubCrash masks a trace's head by the log profile; "" when no scrubber can be built.
func scrubCrash(s string) string {
	sc, err := redact.BuildScrubber(redact.ProfileLog, nil)
	if err != nil {
		return ""
	}
	return string(sc.Scrub(nil, []byte(s)))
}

// noteCrash adds trace to the list; a list that cannot be read or written is left alone.
func noteCrash(f crashes.Files, t crashes.Trace) error {
	b, err := f.Read()
	if err != nil {
		return err
	}
	l, err := crashes.Parse(b)
	if err != nil {
		return err
	}
	l, changed := crashes.Add(l, t, scrubCrash)
	if !changed {
		return nil
	}
	out, err := json.Marshal(l)
	if err != nil {
		return err
	}
	return f.Write(out)
}

// crashArea notes the run before's crash once and registers crashes.*.
func (p Places) crashArea(clk clock.Clock) area {
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		files := crashFiles{p}
		if text := p.lastCrash(); len(text) > 0 {
			_ = noteCrash(files, crashes.Trace{Program: crashProgram, Version: revision(debug.ReadBuildInfo), Found: clk.Wall().Unix(), Text: text})
		}
		if p.StateRoot != "" {
			crashImport{dir: filepath.Join(p.StateRoot, folderName), files: files, clk: clk}.start()
		}
		a, err := crashes.New(crashes.Deps{Files: files, Audit: gp.Audit})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}
