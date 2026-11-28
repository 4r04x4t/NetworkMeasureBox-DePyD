package routerd

import (
	"errors"
	"sync/atomic"

	"nmb/internal/probe/outage"
	"nmb/internal/statefile"
)

// The seal of the probe's writes at the stop (package FIX-stopspeed, fault KF-0509). The stop
// waits for the recorder's goroutine with a bound (DIAG-1), because a write to a stick that
// hangs cannot be waited for; a recorder it leaves, and one whose channel stays open because the
// engine did not end in its share, goes on until the process exits. The stop therefore sets the
// seal before it returns, on every path, and the places that write for the probe look at it:
// the recorder before a batch, after its look at the stick and before the file in the run
// folder; the outage engine's stick folder through sealedStick. From the seal on no write of
// the probe starts. A write that has passed its look is not stopped: it ends inside the
// recorder's share, or, on a stick that hangs inside the write, whenever the stick answers. The
// speed store has a seal of its own (speedstore.Store.Seal, stopSpeed).

// stopSeal is set once, by the daemon's loop at the stop, and read by the recorder's goroutine.
type stopSeal struct{ on atomic.Bool }

func (s *stopSeal) set() { s.on.Store(true) }

// sealed: the stop has sealed the writes (a recorder without a seal, in tests, is never sealed).
func (s *stopSeal) sealed() bool { return s != nil && s.on.Load() }

// errSealed is the answer of a stick folder that is asked for after the seal.
var errSealed = errors.New("routerd: stopping, the data stick is not written any more")

// sealedStick is open with the seal looked at before it and after it (the look at the mount can
// hang as a write can): a sealed stick is not there, as one that is not mounted.
func sealedStick(seal *stopSeal, open func() (*statefile.Dir, error)) func() (*statefile.Dir, error) {
	if open == nil {
		return nil
	}
	return func() (*statefile.Dir, error) {
		if seal.sealed() {
			return nil, errSealed
		}
		dir, err := open()
		if err == nil && seal.sealed() {
			_ = dir.Close()
			return nil, errSealed
		}
		return dir, err
	}
}

// sealedProbe is the probe's configuration with the outage engine's stick behind the seal; the
// profile's own value is not changed.
func (dm *daemon) sealedProbe() *ProbeConfig {
	if dm.probe == nil {
		return nil
	}
	cfg := *dm.probe
	cfg.Outage.Stick = sealedStick(&dm.seal, cfg.Outage.Stick)
	return &cfg
}

// sweepOutageTemp removes the temporary files a killed write of the outage engine's state file
// left on the stick, before the engine starts: only that name's (the folder is shared with the
// speed store, which sweeps its own), at most statefile.MaxSweep, never through a link. Best
// effort: a stick that is not there or a sweep that fails changes nothing else.
func sweepOutageTemp(open func() (*statefile.Dir, error)) {
	if open == nil {
		return
	}
	dir, err := open()
	if err != nil {
		return
	}
	_, _ = dir.SweepOf(outage.StateName)
	_ = dir.Close()
}
