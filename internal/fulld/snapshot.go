//go:build !router

package fulld

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"nmb/internal/clock"
	"nmb/internal/obs/log"
)

// The debug snapshot (Python nmb/report/invasive_logger.py): once an hour nmbd writes the
// passive AI summary, which the redaction scrubber has already cleaned (secrets, chat id, SSID,
// public and MAC addresses), into its state folder; the maintenance root helper copies it to
// the FAT boot partition, so a box that no longer answers can still be diagnosed from the card.
// No probe runs for it (passive bundle) and its size is capped at SnapshotMax.
const (
	SnapshotName  = "debug-snapshot.md"
	SnapshotMax   = 256 << 10
	snapshotFirst = 3 * time.Minute
	snapshotEvery = time.Hour
	snapshotWait  = 60 * time.Second
	snapshotCut   = "\n\n*(cut at the snapshot's size limit)*\n"
)

// startSnapshot starts the snapshot in the state folder; none without one (tests).
func (p Places) startSnapshot(clk clock.Clock) {
	if p.StateRoot != "" {
		startDebugSnapshot(p.llm, filepath.Join(p.StateRoot, folderName), clk, p.logger())
	}
}

// startDebugSnapshot writes the snapshot snapshotFirst after the start, then every hour.
func startDebugSnapshot(l *llmLive, dir string, clk clock.Clock, lg *log.Logger) {
	go func() {
		if clk.Sleep(context.Background(), snapshotFirst) != nil {
			return
		}
		t := clk.NewTicker(snapshotEvery)
		for {
			if err := writeSnapshot(l, dir, clk); err != nil && lg != nil {
				lg.WarnErr("debug_snapshot_failed", "the debug snapshot was not written", err)
			}
			<-t.C()
		}
	}()
}

func writeSnapshot(l *llmLive, dir string, clk clock.Clock) error {
	ctx, cancel := clk.WithTimeout(context.Background(), snapshotWait)
	defer cancel()
	text, ok, err := l.make(ctx, false)
	if !ok || err != nil {
		return err
	}
	return writeCapped(filepath.Join(dir, SnapshotName), capText(text))
}

// capText keeps the text within SnapshotMax bytes, with a note where it was cut.
func capText(s string) []byte {
	if len(s) <= SnapshotMax {
		return []byte(s)
	}
	return []byte(s[:SnapshotMax-len(snapshotCut)] + snapshotCut)
}

// writeCapped replaces p through a temporary file of the daemon's user alone.
func writeCapped(p string, b []byte) error {
	tmp := p + ".tmp"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, stateFileMode) // #nosec G304 -- the daemon's state folder
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	if err := errors.Join(werr, f.Sync(), f.Close()); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, p)
}
