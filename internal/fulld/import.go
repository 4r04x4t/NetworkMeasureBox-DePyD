//go:build !router

package fulld

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nmb/internal/probe/minute"
	"nmb/internal/probe/outage"
	"nmb/internal/speedstore"
	"nmb/internal/store"
	"nmb/internal/store/sqlite"
)

// The one-time import of the file history into the database (package S-02x; orchestrator
// 2026-12-03): the minute files (pm-*.txt), the outage lists (outages-*.txt) of the state
// folder and the speed result store's rows, all below the floor (the minute the history was
// opened). The store writes them in one transaction with an import row, so a later start does
// nothing. The files stay where they are (the router build and a rollback still read them).

const (
	importFiles   = 4096 // files of one kind read at most
	importLineMax = 4096 // an outage line longer than this is skipped
	importTimeout = 5 * time.Minute
)

// Import starts the one-time import with the speed result store's rows (routerd.HistorySink);
// it returns at once.
func (h *History) Import(rows []speedstore.Row) {
	if h.db == nil || h.files == "" {
		return
	}
	floor := h.clk.Wall().Truncate(time.Minute)
	h.imports.Add(1)
	go func() {
		defer h.imports.Done()
		ctx, cancel := context.WithTimeout(context.Background(), importTimeout)
		defer cancel()
		if done, _ := h.db.Imported(ctx); done {
			return
		}
		im := sqlite.Import{Floor: floor, Minutes: h.fileMinutes(), Outages: fileOutages(h.files)}
		for _, r := range rows {
			im.Speeds = append(im.Speeds, speedRow(r))
		}
		if _, err := h.db.ImportFiles(ctx, im); err != nil {
			h.dropped.Add(1)
		}
	}()
}

// stateFiles lists the regular files of dir matching pattern, at most importFiles.
func stateFiles(dir, pattern string) []string {
	m, _ := filepath.Glob(filepath.Join(dir, pattern))
	var out []string
	for _, p := range m {
		if fi, err := os.Lstat(p); err == nil && fi.Mode().IsRegular() && len(out) < importFiles {
			out = append(out, p)
		}
	}
	return out
}

// fileMinutes reads every minute line of the known targets; a bad line or file is skipped.
func (h *History) fileMinutes() []sqlite.ImportMinute {
	var out []sqlite.ImportMinute
	for _, p := range stateFiles(h.files, "pm-*.txt") {
		f, err := os.Open(p) // #nosec G304 -- a regular file of the daemon's own state folder, no link
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, minute.LineMax+1), minute.LineMax+1)
		if !sc.Scan() || sc.Text() != minute.Header {
			_ = f.Close()
			continue
		}
		for sc.Scan() {
			s, addr, err := minute.ParseLine(sc.Text())
			id, ok := h.byAddr[addr]
			if err != nil || !ok {
				continue
			}
			m := sqlite.ImportMinute{TargetID: id, TS: time.UnixMilli(s.Minute * 60_000).UTC(),
				Sent: int64(s.Sent), Lost: int64(s.Lost)}
			if s.HasRTT {
				m.RTTMin, m.RTTAvg = store.Some(int64(s.Min)), store.Some(int64(s.Avg))
				m.RTTMax, m.RTTP95 = store.Some(int64(s.Max)), store.Some(int64(s.P95))
			}
			if s.HasJitter {
				m.JitterUs = store.Some(int64(s.Jitter))
			}
			out = append(out, m)
		}
		_ = f.Close()
	}
	return out
}

// fileOutages reads the closed outages of the outage lists; a bad line is skipped.
func fileOutages(dir string) []store.Outage {
	var out []store.Outage
	for _, p := range stateFiles(dir, "outages-*.txt") {
		f, err := os.Open(p) // #nosec G304 -- a regular file of the daemon's own state folder, no link
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, importLineMax), importLineMax)
		if !sc.Scan() || sc.Text() != outage.ListHeader {
			_ = f.Close()
			continue
		}
		for sc.Scan() {
			var r outage.Row
			if json.Unmarshal(sc.Bytes(), &r) != nil || r.StartTS <= 0 || r.EndTS < r.StartTS {
				continue
			}
			o := store.Outage{Start: time.UnixMilli(r.StartTS).UTC(), End: store.Some(time.UnixMilli(r.EndTS).UTC()),
				CauseCode: store.Some(strings.TrimSpace(r.Cause)), DurationMS: store.Some(r.DurationMs)}
			if r.DurationSrc != "" {
				o.DurationSource = store.Some(r.DurationSrc)
			}
			out = append(out, o)
		}
		_ = f.Close()
	}
	return out
}
