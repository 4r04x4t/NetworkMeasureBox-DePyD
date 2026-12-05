// Package storeguard keeps room free on the disk of the box's own data (package GAPS-4 item 3;
// Python's common/storage_guard.py). The floor is scaled to the disk: 15 % up to 2 GB, 10 % up
// to 16 GB, 5 % above, never under 200 MB nor over 2 GB, or the owner's min_free_mb. Below it,
// the steps run in their order (the oldest of the box's own data first) until 25 % more than the
// floor is free. The package deletes nothing itself: the steps are the caller's, each bounded to
// its own folder or store.
package storeguard

import (
	"context"
	"errors"
)

// Bounds of the floor.
const (
	MB         = int64(1) << 20
	gb         = int64(1) << 30
	minFloor   = 200 * MB
	maxFloor   = 2048 * MB
	MaxOwnerMB = 100000 // the setting's range (spec storage.min_free_mb)
)

// Floor is the room kept free on a disk of total bytes; minFreeMB > 0 (at most MaxOwnerMB)
// replaces the scaled one.
func Floor(total, minFreeMB int64) int64 {
	if minFreeMB > 0 && minFreeMB <= MaxOwnerMB {
		return minFreeMB * MB
	}
	var f int64
	switch {
	case total <= 2*gb:
		f = total * 15 / 100
	case total <= 16*gb:
		f = total / 10
	default:
		f = total / 20
	}
	return min(max(f, minFloor), maxFloor)
}

// Goal is the room a cleanup stops at: 25 % more than the floor.
func Goal(floor int64) int64 { return floor + floor/4 }

// Usage is the disk's size and free room in bytes.
type Usage struct{ Total, Free int64 }

// Step frees room; enough reports the goal reached (asked between deletions). It answers a
// short note of what it deleted ("" when nothing); it never names a secret.
type Step struct {
	Name string
	Run  func(ctx context.Context, enough func() bool) (string, error)
}

// Result is one check.
type Result struct {
	Status  string   `json:"status"` // ok, cleaned, still_full, off, unreadable
	TotalMB int64    `json:"total_mb"`
	FreeMB  int64    `json:"free_mb"`
	FloorMB int64    `json:"floor_mb"`
	Done    []string `json:"done,omitempty"`
}

// Statuses of Result.
const (
	StatusOK         = "ok"
	StatusCleaned    = "cleaned"
	StatusStillFull  = "still_full"
	StatusOff        = "off"
	StatusUnreadable = "unreadable"
)

// ErrNoUsage means the disk could not be read.
var ErrNoUsage = errors.New("storeguard: the disk's usage cannot be read")

// Check reads the disk and, below the floor, runs the steps in order until the goal is free.
// A step's error is noted and the next step runs.
func Check(ctx context.Context, usage func() (Usage, error), minFreeMB int64, steps []Step) Result {
	u, err := usage()
	if err != nil || u.Total <= 0 {
		return Result{Status: StatusUnreadable}
	}
	floor := Floor(u.Total, minFreeMB)
	res := Result{Status: StatusOK, TotalMB: u.Total / MB, FreeMB: u.Free / MB, FloorMB: floor / MB}
	if u.Free >= floor {
		return res
	}
	goal := Goal(floor)
	free := func() int64 {
		if v, err := usage(); err == nil {
			return v.Free
		}
		return 0
	}
	enough := func() bool { return free() >= goal || ctx.Err() != nil }
	for _, s := range steps {
		if enough() {
			break
		}
		note, err := s.Run(ctx, enough)
		switch {
		case err != nil:
			res.Done = append(res.Done, s.Name+": failed")
		case note != "":
			res.Done = append(res.Done, s.Name+": "+note)
		}
	}
	f := free()
	res.FreeMB, res.Status = f/MB, StatusStillFull
	if f >= floor {
		res.Status = StatusCleaned
	}
	return res
}
