package statefile

import (
	"errors"
	"syscall"
)

// Sweep limits (brief 3.11.4; O-F04-343).
const (
	MaxSweep       = 64      // temporary files removed per start, at most
	maxSweepScan   = 1 << 16 // folder entries looked at per sweep, at most
	direntBufBytes = 8 << 10
)

// SweepResult says what a sweep did: how many stale temporary files it removed, and whether
// more were left (they go at the next start).
type SweepResult struct {
	Removed int
	More    bool
}

// Sweep removes, through this folder's descriptor only, the entries whose names match the
// temporary-name pattern ^\.[a-z0-9_.-]{1,64}\.[0-9]{1,10}\.[0-9a-f]{16}\.tmp$ (left by a crash
// or a power cut between create and rename), at most MaxSweep per call. It uses unlinkat, which
// removes a link itself and never follows it, and leaves folders and every other name alone. A
// component calls it at start on its own folders only, never on Python's or another
// component's. The temporary names of writes this handle has in progress (WriteAtomic,
// ListenUnix) are left, so a Sweep after the start cannot break a write of the same process.
func (d *Dir) Sweep() (SweepResult, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.closed {
		return SweepResult{}, &Error{Op: "sweep", File: d.label, Reason: ReasonClosed}
	}
	d.sweep.Lock()
	defer d.sweep.Unlock()
	if err := d.ops.SeekStart(d.fd); err != nil {
		return SweepResult{}, &Error{Op: "sweep", File: d.label, Reason: ReasonIO, Err: err}
	}
	var res SweepResult
	buf := make([]byte, direntBufBytes)
	for scanned := 0; scanned < maxSweepScan && !res.More; {
		n, err := d.ops.ReadDirent(d.fd, buf)
		if err != nil {
			return res, &Error{Op: "sweep", File: d.label, Reason: ReasonIO, Err: err}
		}
		if n <= 0 {
			break
		}
		_, count, names := syscall.ParseDirent(buf[:n], -1, nil)
		scanned += count
		if err := d.removeTemps(names, &res); err != nil {
			return res, err
		}
	}
	return res, nil
}

// removeTemps removes the temporary names of one batch of entries.
func (d *Dir) removeTemps(names []string, res *SweepResult) error {
	for _, name := range names {
		if !isTempName(name) || d.held(name) {
			continue
		}
		if res.Removed == MaxSweep {
			res.More = true
			return nil
		}
		err := d.ops.Unlinkat(d.fd, name)
		switch {
		case err == nil:
			res.Removed++
		case errors.Is(err, syscall.ENOENT), errors.Is(err, syscall.EISDIR), errors.Is(err, syscall.EPERM):
			// gone meanwhile, or a folder of that name: left alone
		default:
			return &Error{Op: "sweep", File: d.label, Reason: ReasonIO, Err: err}
		}
	}
	return nil
}
