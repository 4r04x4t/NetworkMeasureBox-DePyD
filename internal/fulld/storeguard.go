//go:build !router

package fulld

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"nmb/internal/clock"
	"nmb/internal/store/sqlite"
	"nmb/internal/storeguard"
)

// The automatic storage guard (package GAPS-4 item 3; Python's common/storage_guard.py): every
// 10 minutes the state disk's free room is checked against the scaled floor; below it the box's
// own data goes, oldest first, until 25 % more than the floor is free: (1) the hourly minute
// files and outage lists of the state folder (the history database holds the same minutes),
// (2) measured rows of the history database, the oldest days first, never inside keep_days
// (below half the floor: never the last day), then a snapshot so the disk copy shrinks. Nothing
// outside the state folder and the history store is deleted; auto_cleanup false turns it off.

const (
	guardEvery = 10 * time.Minute
	guardFirst = 2 * time.Minute
	// guardFileAge spares the minute file still being written.
	guardFileAge = 2 * time.Hour
	guardFiles   = 5000 // files looked at in one check
)

// guardFilePatterns are the state folder's files the guard may delete.
func guardFilePatterns() []string { return []string{"pm-*.txt", "outages-*.txt"} }

// guardDays are the purge horizons tried in turn, oldest first (each above keep_days is used).
func guardDays() []int { return []int{365, 180, 90, 60, 30, 14, 7, 3, 2, 1} }

// statfsUsage is the room of the file system that holds dir.
func statfsUsage(dir string) func() (storeguard.Usage, error) {
	return func() (storeguard.Usage, error) {
		var st unix.Statfs_t
		if err := unix.Statfs(dir, &st); err != nil {
			return storeguard.Usage{}, storeguard.ErrNoUsage
		}
		bs := int64(st.Bsize)                                                                   // #nosec G115 -- a block size fits int64
		return storeguard.Usage{Total: int64(st.Blocks) * bs, Free: int64(st.Bavail) * bs}, nil // #nosec G115 -- file system sizes fit int64
	}
}

// guardSettings are keep_days, min_free_mb and auto_cleanup of [storage].
func guardSettings(m map[string]string) (keep int, minFreeMB int64, on bool) {
	keep = 7
	if n, err := strconv.Atoi(m["storage.keep_days"]); err == nil && n >= 1 && n <= 3650 {
		keep = n
	}
	if n, err := strconv.ParseInt(m["storage.min_free_mb"], 10, 64); err == nil && n >= 0 && n <= storeguard.MaxOwnerMB {
		minFreeMB = n
	}
	return keep, minFreeMB, m["storage.auto_cleanup"] != "false"
}

// oldStateFiles are the guard's files of the state folder older than guardFileAge, oldest first.
func oldStateFiles(dir string, now time.Time) []string {
	type f struct {
		name string
		mod  time.Time
	}
	var fs []f
	for _, pat := range guardFilePatterns() {
		m, _ := filepath.Glob(filepath.Join(dir, pat))
		for _, p := range m {
			fi, err := os.Lstat(p)
			if err == nil && fi.Mode().IsRegular() && now.Sub(fi.ModTime()) > guardFileAge && len(fs) < guardFiles {
				fs = append(fs, f{filepath.Base(p), fi.ModTime()})
			}
		}
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i].mod.Before(fs[j].mod) })
	out := make([]string, len(fs))
	for i, x := range fs {
		out[i] = x.name
	}
	return out
}

// fileStep deletes the old minute files and outage lists through the checked state folder.
func (p Places) fileStep(now func() time.Time) storeguard.Step {
	return storeguard.Step{Name: "state files", Run: func(_ context.Context, enough func() bool) (string, error) {
		names := oldStateFiles(filepath.Join(p.StateRoot, folderName), now())
		if len(names) == 0 {
			return "", nil
		}
		dir, err := p.openState()
		if err != nil {
			return "", err
		}
		defer func() { _ = dir.Close() }()
		n := 0
		for _, name := range names {
			if enough() {
				break
			}
			if dir.Remove(name) == nil {
				n++
			}
		}
		return strconv.Itoa(n) + " oldest files deleted", nil
	}}
}

// rowStep purges measured rows, the oldest days first, down to keepDays (critical: 1 day kept).
func rowStep(st *sqlite.Store, now func() time.Time, keepDays func() int) storeguard.Step {
	return storeguard.Step{Name: "measurements", Run: func(ctx context.Context, enough func() bool) (string, error) {
		keep := keepDays()
		var done []string
		for _, d := range guardDays() {
			if d < keep || enough() {
				break
			}
			note, err := purgeDays(ctx, st, now(), d)
			if note != "" {
				done = append(done, note)
			}
			if err != nil {
				return strings.Join(done, ", "), err
			}
		}
		return strings.Join(done, ", "), nil
	}}
}

// purgeDays deletes the measured rows older than d days and writes the disk copy again.
func purgeDays(ctx context.Context, st *sqlite.Store, now time.Time, d int) (string, error) {
	res, err := st.Purge(ctx, now, syncedNow(), d)
	if err != nil {
		return "", err
	}
	var rows int64
	for _, n := range res {
		rows += n
	}
	if rows == 0 {
		return "", nil
	}
	return "rows older than " + strconv.Itoa(d) + " days: " + strconv.FormatInt(rows, 10), st.Snapshot(ctx)
}

// runGuard checks every guardEvery for the daemon's life.
func (p Places) runGuard(clk clock.Clock, st *sqlite.Store, warn func(event, msg, reason string)) {
	wait := guardFirst
	for {
		t := clk.NewTimer(wait)
		<-t.C()
		t.Stop()
		wait = guardEvery
		r, ran := p.guardOnce(context.Background(), clk, st)
		if ran && warn != nil && len(r.Done) > 0 {
			warn("storage_guard", "disk almost full: "+strconv.FormatInt(r.FreeMB, 10)+" MB free, floor "+
				strconv.FormatInt(r.FloorMB, 10)+" MB; "+strings.Join(r.Done, "; "), r.Status)
		}
	}
}

// guardOnce is one check; false when auto_cleanup is off.
func (p Places) guardOnce(ctx context.Context, clk clock.Clock, st *sqlite.Store) (storeguard.Result, bool) {
	keep, minFree, on := guardSettings(boxConf{p}.stored())
	if !on {
		return storeguard.Result{Status: storeguard.StatusOff}, false
	}
	usage := statfsUsage(p.StateRoot)
	steps := []storeguard.Step{p.fileStep(clk.Wall)}
	if st != nil {
		u, err := usage()
		critical := err == nil && u.Free < storeguard.Floor(u.Total, minFree)/2
		steps = append(steps, rowStep(st, clk.Wall, func() int {
			if critical {
				return 1
			}
			return keep
		}))
	}
	return storeguard.Check(ctx, usage, minFree, steps), true
}
