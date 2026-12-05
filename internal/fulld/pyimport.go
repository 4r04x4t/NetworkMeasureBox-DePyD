//go:build !router

package fulld

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"nmb/internal/store/sqlite"
)

// nmbd --import-python <file> (package C-02c; orchestrator 2026-12-03): the one-time import of a
// Python NMB database into the history store. Root checks the file (read-only: a Python NMB
// database with the four tables) and copies it into the store's state folder as the daemon's file
// (0600, fchown; the general seccomp filter allows no setuid and no chown by path). The daemon
// imports it at its next start, in the background: only rows below the floor (the native box's
// first minute, or the start), each row once, then the import row; the copy is deleted when the
// import is done or refused. A stop part-way leaves the copy, and the next start goes on.

const (
	pyBatch     = 20000
	pyTimeout   = 30 * time.Minute
	pyStageName = "python-import.db"
	pyMaxBytes  = 4 << 30
)

// PyImportDeps are what ImportPython takes from the machine.
type PyImportDeps struct {
	Places Places
	UID    int
	Daemon func() (uid, gid uint32, reason string) // the daemon's user
}

// ImportPythonSystem is --import-python of the real machine.
func ImportPythonSystem(path string, stdout, stderr io.Writer) int {
	m := realMachine()
	return ImportPython(PyImportDeps{Places: System(), UID: m.getuid(), Daemon: func() (uint32, uint32, string) { return daemonIDs(m) }},
		path, stdout, stderr)
}

// ImportPython checks the file and stages it for the daemon; one JSON line on success.
func ImportPython(d PyImportDeps, path string, stdout, stderr io.Writer) int {
	refuse := func(reason string) int {
		_, _ = fmt.Fprintf(stderr, "import-python: refused: %s\n", reason)
		return 1
	}
	switch {
	case d.UID != rootUID:
		return refuse("root only")
	case !d.Places.Known:
		return refuse(d.Places.Reason)
	}
	uid, gid, reason := d.Daemon()
	if reason != "" {
		return refuse(reason)
	}
	py, err := sqlite.OpenPython(path)
	if err != nil {
		return refuse("not a readable Python NMB database")
	}
	_ = py.Close()
	dst := filepath.Join(d.Places.StateRoot, historyFolder, pyStageName)
	n, err := stageCopy(path, dst, int(uid), int(gid))
	switch {
	case errors.Is(err, os.ErrExist):
		return refuse("a Python database already waits for the import (" + dst + ")")
	case err != nil:
		return refuse("copy: " + err.Error())
	}
	line, _ := json.Marshal(map[string]any{"staged": dst, "bytes": n,
		"next": "restart nmbd.service; the daemon imports it in the background"})
	_, _ = fmt.Fprintf(stdout, "%s\n", line)
	return 0
}

// stageCopy copies src (a regular file, no link) to dst (new, no link), owned uid:gid, 0600.
func stageCopy(src, dst string, uid, gid int) (int64, error) {
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- root's own argument, read only, no link
	if err != nil {
		return 0, err
	}
	defer func() { _ = in.Close() }()
	if fi, err := in.Stat(); err != nil || !fi.Mode().IsRegular() || fi.Size() > pyMaxBytes {
		return 0, errors.New("not a regular file of at most 4 GiB")
	}
	tmp := dst + ".tmp"
	_ = os.Remove(tmp)
	if _, err := os.Lstat(dst); err == nil {
		return 0, os.ErrExist
	}
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600) // #nosec G304 -- the store's state folder
	if err != nil {
		return 0, err
	}
	// plain read and write: no copy_file_range or sendfile, which the filter does not allow
	n, err := io.Copy(struct{ io.Writer }{out}, struct{ io.Reader }{io.LimitReader(in, pyMaxBytes)})
	if err == nil {
		err = out.Chown(uid, gid)
	}
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, dst)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return n, err
}

// importStaged is the daemon's side: import the staged file, if there is one, and delete it when
// done or refused (kept when the import was stopped, for the next start).
func (h *History) importStaged(dir string) {
	path := filepath.Join(dir, pyStageName)
	if _, err := os.Lstat(path); err != nil || h.db == nil {
		return
	}
	h.imports.Add(1)
	go func() {
		defer h.imports.Done()
		ctx, cancel := context.WithTimeout(context.Background(), pyTimeout)
		defer cancel()
		go func() {
			select {
			case <-h.stop:
				cancel()
			case <-ctx.Done():
			}
		}()
		py, err := sqlite.OpenPython(path)
		if err != nil {
			_ = os.Remove(path)
			return
		}
		_, err = importPy(ctx, py, h.db, h.clk.Wall())
		_ = py.Close()
		if err == nil || errors.Is(err, sqlite.ErrImported) {
			_ = os.Remove(path)
		}
	}()
}

func importPy(ctx context.Context, py *sqlite.PyReader, st *sqlite.Store, now time.Time) (sqlite.PyCounts, error) {
	var total sqlite.PyCounts
	floor, err := st.PythonFloor(ctx, now)
	if err != nil {
		return total, err
	}
	targets, err := py.Targets()
	if err != nil {
		return total, err
	}
	ids := ensureTargets(ctx, st, targets)
	add := func(c sqlite.PyCounts) { addCounts(&total, c) }
	c, err := importPyMinutes(ctx, py, st, sqlite.PyBatch{Floor: floor, Targets: ids})
	add(c)
	if err != nil {
		return total, err
	}
	outs, err := py.Outages()
	if err != nil {
		return total, err
	}
	c, err = st.ImportPythonBatch(ctx, sqlite.PyBatch{Floor: floor, Outages: outs})
	if err != nil {
		return total, err
	}
	add(c)
	var after int64
	for {
		rows, err := py.Speeds(after, pyBatch/4)
		if err != nil {
			return total, err
		}
		if len(rows) == 0 {
			break
		}
		after = rows[len(rows)-1].ID
		c, err := st.ImportPythonBatch(ctx, sqlite.PyBatch{Floor: floor, Speeds: rows})
		if err != nil {
			return total, err
		}
		add(c)
	}
	return total, st.MarkPythonImported(ctx, floor, total)
}

// ensureTargets creates the Python targets in the store and maps their Python ids to the
// store's; targets with oversized fields or that fail are skipped.
func ensureTargets(ctx context.Context, st *sqlite.Store, targets []sqlite.PyTarget) map[int64]int64 {
	ids := map[int64]int64{}
	for _, t := range targets {
		if len(t.Addr) == 0 || len(t.Addr) > 255 || len(t.Label) > 64 || len(t.Role) > 64 {
			continue
		}
		r, err := st.EnsureTarget(ctx, t.Addr, t.Label, t.Role)
		if err != nil {
			continue
		}
		ids[t.ID] = r.ID
	}
	return ids
}

// importPyMinutes copies the Python minutes in pages of pyBatch; base carries the floor and
// target map. The counts cover the pages done, also on error.
func importPyMinutes(ctx context.Context, py *sqlite.PyReader, st *sqlite.Store, base sqlite.PyBatch) (sqlite.PyCounts, error) {
	var total sqlite.PyCounts
	var ts, tgt int64
	for {
		rows, err := py.Minutes(ts, tgt, pyBatch)
		if err != nil || len(rows) == 0 {
			return total, err
		}
		b := base
		b.Minutes = rows
		c, err := st.ImportPythonBatch(ctx, b)
		if err != nil {
			return total, err
		}
		addCounts(&total, c)
		ts, tgt = rows[len(rows)-1].TS, rows[len(rows)-1].Target
	}
}

// addCounts adds c to total.
func addCounts(total *sqlite.PyCounts, c sqlite.PyCounts) {
	total.Minutes += c.Minutes
	total.Outages += c.Outages
	total.Speeds += c.Speeds
	total.Skipped += c.Skipped
	total.Refused += c.Refused
}
