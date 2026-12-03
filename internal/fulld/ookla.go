//go:build !router

package fulld

import (
	"encoding/json"
	"net"
	"net/netip"
	"path/filepath"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/ookla"
	"nmb/internal/speed/runner"
)

// Ookla on the general build (package M-10; owner, 2026-12-03): the owner's acceptance and the
// install record are files of the daemon's state folder (written by nmbd --ookla-accept and
// --ookla-install as root); the program lives root-owned in STATE/thirdparty/ookla/<version>/
// and its home in STATE/ookla-home (owned by the daemon's user). Both folders are made by the
// installer: the filter of nmbd has no mkdir. The engine runs only when both records are valid
// for the pinned version and archive.

// ooklaPlaces are the engine's folders below the state root.
type ooklaPlaces struct{ root string }

func (o ooklaPlaces) programDir() string {
	return filepath.Join(o.root, "thirdparty", "ookla", ookla.PinnedVersion)
}
func (o ooklaPlaces) home() string { return filepath.Join(o.root, "ookla-home") }
func (o ooklaPlaces) tmp() string  { return filepath.Join(o.home(), "tmp") }

// ooklaRecords reads the acceptance and the install record; ok false when either is missing,
// malformed or not for each other.
func ooklaRecords(st rtrState) (ookla.Acceptance, ookla.Install, bool) {
	if st.o.Open == nil {
		return ookla.Acceptance{}, ookla.Install{}, false
	}
	ab, ok1 := st.Read(ookla.FileAcceptance)
	ib, ok2 := st.Read(ookla.FileInstall)
	if !ok1 || !ok2 {
		return ookla.Acceptance{}, ookla.Install{}, false
	}
	a, err1 := ookla.ParseAcceptance(ab)
	in, err2 := ookla.ParseInstall(ib)
	if err1 != nil || err2 != nil || !a.ValidFor(in) {
		return ookla.Acceptance{}, ookla.Install{}, false
	}
	return a, in, true
}

// ooklaEngine is M-10's engine in the general set: made from the state records at each job,
// refused (engine_config row) while they are missing; Ookla's hourly rule
// (speedtest.ookla_interval_min) holds runs a person did not start.
func ooklaEngine(state StateOpener, stateRoot string) runner.EngineMaker {
	pl := ooklaPlaces{root: stateRoot}
	return runner.EngineMaker{
		Code:    ookla.Code,
		Version: ookla.EngineVersion,
		Make: func(speedconf.Settings) (speed.Engine, error) {
			a, in, _ := ooklaRecords(rtrState{o: state})
			e, err := ookla.New(ookla.Deps{Home: pl.home(), TmpDir: pl.tmp(), Install: in, Acceptance: a,
				Addrs: ifaceAddrs})
			if err != nil {
				return nil, err // no typed nil in the interface
			}
			return e, nil
		},
		Bounds: func(speedconf.Settings) (time.Duration, uint64) { return ookla.RunBound(), ookla.Overshoot() },
		MinInterval: func(st speedconf.Settings) time.Duration {
			return time.Duration(st.Speedtest.OoklaIntervalMin) * time.Minute
		},
	}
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
