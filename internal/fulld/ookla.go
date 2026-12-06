//go:build !router

package fulld

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"path/filepath"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/ooklasvc"
	"nmb/internal/speed"
	"nmb/internal/speed/ookla"
	"nmb/internal/speed/runner"
)

// Ookla on the general build (package M-10; owner, 2026-12-03): the owner's acceptance and the
// install record are files of the daemon's state folder (written by nmbd --ookla-accept and
// --ookla-install as root); the program lives root-owned in STATE/nmb-ookla/<version>/ and is
// started only by nmb-ookla.service (its own user, whose home is STATE/nmb-ookla/home): nmbd's
// filter allows no fork or exec, so the engine asks the service over its socket. The engine
// runs only when both records are valid for the pinned version and archive.

// ooklaPlaces are the service's folders below the state root (STATE/nmb-ookla).
type ooklaPlaces struct{ root string }

func ooklaPlacesOf(stateRoot string) ooklaPlaces {
	return ooklaPlaces{root: filepath.Join(stateRoot, filepath.Base(ooklasvc.Base))}
}
func (o ooklaPlaces) programDir() string { return ooklasvc.ProgramDir(o.root) }
func (o ooklaPlaces) home() string       { return ooklasvc.HomeDir(o.root) }

// ooklaRecords reads the acceptance and the install record; ok false when either is missing,
// malformed or not for each other. Without the state's install record the root-owned copy
// beside the program counts (installed is a fact of the program, not of the acceptance: a
// withdraw on the web page and a new accept drop the state's copy only; package SETUPCOL2).
func ooklaRecords(st rtrState, rootCopy func() (ookla.Install, error)) (ookla.Acceptance, ookla.Install, bool) {
	if st.o.Open == nil {
		return ookla.Acceptance{}, ookla.Install{}, false
	}
	ab, ok1 := st.Read(ookla.FileAcceptance)
	if !ok1 {
		return ookla.Acceptance{}, ookla.Install{}, false
	}
	a, err1 := ookla.ParseAcceptance(ab)
	in, err2 := stateInstall(st, rootCopy)
	if err1 != nil || err2 != nil || !a.ValidFor(in) {
		return ookla.Acceptance{}, ookla.Install{}, false
	}
	return a, in, true
}

// stateInstall is the state's install record, else the root-owned copy (nil: none).
func stateInstall(st rtrState, rootCopy func() (ookla.Install, error)) (ookla.Install, error) {
	if ib, ok := st.Read(ookla.FileInstall); ok {
		return ookla.ParseInstall(ib)
	}
	if rootCopy == nil {
		return ookla.Install{}, errors.New("fulld: no Ookla install record")
	}
	return rootCopy()
}

// ooklaRootCopy reads the install record the helper wrote beside the program.
func ooklaRootCopy() (ookla.Install, error) { return ooklasvc.LoadInstall(ooklasvc.Base) }

// ooklaEngine is M-10's engine in the general set: made from the state records at each job,
// refused (engine_config row) while they are missing; Ookla's hourly rule
// (speedtest.ookla_interval_min) holds runs a person did not start.
func ooklaEngine(state StateOpener, dial ooklasvc.Dial, fo *ooklaFO) runner.EngineMaker {
	if fo == nil {
		fo = newFailover(state, nil)
	}
	return runner.EngineMaker{
		Code:    ookla.Code,
		Version: ookla.EngineVersion,
		Make: func(speedconf.Settings) (speed.Engine, error) {
			a, in, _ := ooklaRecords(rtrState{o: state}, ooklaRootCopy)
			chosen := storedServerID(state) // the default server of the box settings (SETWEB)
			conf := fo.Conf()
			e, err := ookla.New(ookla.Deps{Install: in, Acceptance: a, Addrs: ifaceAddrs, Exec: ooklasvc.Client(dial),
				ServerID: chosen, Fallback: conf.IDs, FallbackAuto: conf.Auto,
				Report: func(r ookla.Report) { fo.Report(chosen, r) }})
			if err != nil {
				return nil, err // no typed nil in the interface
			}
			return e, nil
		},
		// a run on a chosen server may start the program up to MaxTries times (OOKLA-FAILOVER)
		Bounds: func(speedconf.Settings) (time.Duration, uint64) {
			if storedServerID(state) != 0 {
				return ookla.RunBound() * ookla.MaxTries, ookla.Overshoot()
			}
			return ookla.RunBound(), ookla.Overshoot()
		},
		// never under Ookla's safe interval (package AUTO; Python OOKLA_SAFE_INTERVAL_SEC)
		MinInterval: func(st speedconf.Settings) time.Duration {
			// every extra start of the newest run counts: one more interval each (OOKLA-FAILOVER)
			return fo.interval(time.Duration(max(st.Speedtest.OoklaIntervalMin, runner.OoklaSafeMin)) * time.Minute)
		},
	}
}

// ooklaDial opens nmb-ookla.service's socket.
func ooklaDial(ctx context.Context) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", ooklasvc.SocketPath)
}

// ifaceAddrs are the interface's addresses at the start of a run (the bind check).
func ifaceAddrs(name string) ([]netip.Addr, error) {
	ifc, err := net.InterfaceByName(name)
	if err != nil {
		return nil, err
	}
	as, err := ifc.Addrs()
	if err != nil {
		return nil, err
	}
	var out []netip.Addr
	for _, a := range as {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, p.Addr())
		}
	}
	return out, nil
}

// pauseStore is runner.PauseStore on the daemon's state folder: one file per engine.
type pauseStore struct{ st rtrState }

func pauseFile(code string) string { return "pause-" + code + ".json" }

func (p pauseStore) Load(code string) (runner.PauseRecord, bool) {
	b, ok := p.st.Read(pauseFile(code))
	var r runner.PauseRecord
	if !ok || json.Unmarshal(b, &r) != nil {
		return runner.PauseRecord{}, false
	}
	return r, true
}

func (p pauseStore) Save(code string, r runner.PauseRecord) error {
	b, _ := json.Marshal(r) // plain types
	return p.st.Write(pauseFile(code), b)
}
