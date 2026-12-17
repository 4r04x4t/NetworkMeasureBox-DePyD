//go:build !router

package fulld

import (
	"context"
	"errors"
	"net/netip"
	"runtime/debug"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/netx"
	"nmb/internal/speed"
	"nmb/internal/speed/cloudflare"
	"nmb/internal/speed/fastcom"
	"nmb/internal/speed/librespeed"
	"nmb/internal/speed/ndt7"
	"nmb/internal/speed/rtr"
	"nmb/internal/speed/runner"
	"nmb/internal/statefile"
	"nmb/internal/statefile/kernrand"

	"golang.org/x/sys/cpu"
)

// The general build's engine set beside iPerf3 (package M-04c, brief M-04c R10): RTR-NetTest
// (M-08), LibreSpeed and Fast.com (M-07), made per job from the settings read for it, as --speedtest-direct makes
// LibreSpeed. Their server names are resolved through the daemon's resolver (netx.Resolver over
// resolv.conf's name servers); iPerf3's resolution stays as it is (the orchestrator's decision).

// engineSet is the set: every engine is made per job, so none is missing at the start. state
// opens the daemon's state folder, where RTR keeps its consent and client UUID per service.
func engineSet(read func() (*debug.BuildInfo, bool), src netx.Sources, state StateOpener, fo *ooklaFO) runner.GeneralOptions {
	if fo == nil {
		fo = newFailover(state, nil)
	}
	return runner.GeneralOptions{
		Engines: []runner.EngineMaker{rtrEngine(Identity(read), state), libreSpeed(Identity(read)), fastCom(Identity(read)),
			ooklaEngine(state, ooklaDial, fo), cloudFlare(Identity(read), src), ndt7Engine(Identity(read), src)},
		Lookup:    lookup(src),
		Pauses:    pauseStore{st: rtrState{o: state}},
		OoklaGone: fo.Gone,
	}
}

// StateOpener opens the daemon's state folder with the rule of its files.
type StateOpener struct {
	Open func() (*statefile.Dir, error)
	Rule statefile.FileRule
	Root string // the state root (STATE), for the folders the installer makes there
}

// rtrEngine is M-08's engine with the build's identity, the system roots, RTR's default control
// service (the [rtr] keys do not exist yet, brief M-08 B1) and rtr_interval_min as loop mode's
// max_delay. It runs only after a person accepted RTR's terms for the service (D5).
func rtrEngine(identity string, state StateOpener) runner.EngineMaker {
	return runner.EngineMaker{
		Code:    rtr.Code,
		Version: rtr.EngineVersion,
		Make: func(st speedconf.Settings) (speed.Engine, error) {
			return rtr.New(rtr.Deps{Random: kernrand.Read, Version: identity, State: rtrState{o: state}},
				rtr.Config{IntervalMin: st.Speedtest.RTRIntervalMin})
		},
		Bounds: func(speedconf.Settings) (time.Duration, uint64) { return rtr.RunBound(), rtr.Overshoot() },
	}
}

// rtrStateMax bounds each RTR state file.
const rtrStateMax = 4 << 10

// rtrState is rtr.State on the daemon's state folder: strict reads (O_NOFOLLOW, owner, size),
// atomic writes with mode 0600.
type rtrState struct{ o StateOpener }

func (s rtrState) rule() statefile.FileRule {
	r := s.o.Rule
	r.MaxBytes, r.AbsentNormal = rtrStateMax, true
	return r
}

func (s rtrState) Read(name string) ([]byte, bool) {
	d, err := s.o.Open()
	if err != nil {
		return nil, false
	}
	defer func() { _ = d.Close() }()
	b, err := d.Read(name, s.rule())
	return b, err == nil
}

func (s rtrState) Write(name string, data []byte) error {
	d, err := s.o.Open()
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.WriteAtomic(name, data, s.rule())
}

func (s rtrState) Remove(name string) error {
	d, err := s.o.Open()
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	var se *statefile.Error
	if err := d.Remove(name); err != nil && !(errors.As(err, &se) && se.Reason == statefile.ReasonMissing) {
		return err
	}
	return nil
}

// libreSpeed is M-17's engine with the build's identity as its User-Agent and the system roots.
func libreSpeed(identity string) runner.EngineMaker {
	return runner.EngineMaker{
		Code:    librespeed.Code,
		Version: librespeed.EngineVersion,
		Make: func(st speedconf.Settings) (speed.Engine, error) {
			return librespeed.New(librespeed.Deps{Random: kernrand.Read, Version: identity},
				librespeed.FromSettings(st.Speedtest.LibreSpeed))
		},
		Bounds: func(st speedconf.Settings) (time.Duration, uint64) {
			c := librespeed.FromSettings(st.Speedtest.LibreSpeed)
			return librespeed.RunBound(c), librespeed.Overshoot(c)
		},
	}
}

// fastCom is M-07's engine with the build's identity as its User-Agent and the system roots
// (no settings of its own yet). Bounds: brief M-04c D9.
func fastCom(identity string) runner.EngineMaker {
	conf := fastComConfig(aesHardware())
	return runner.EngineMaker{
		Code:    fastcom.Code,
		Version: fastcom.EngineVersion,
		Make: func(speedconf.Settings) (speed.Engine, error) {
			return fastcom.New(fastcom.Deps{Random: kernrand.Read, Version: identity}, conf)
		},
		Bounds: func(speedconf.Settings) (time.Duration, uint64) { return fastcom.RunBound(), fastcom.Overshoot() },
	}
}

// cloudFlare is M-06's engine (M-04c3): the build's identity as its User-Agent, names through
// the daemon's resolver, the system roots, tcp_rmem max for its budget estimate.
func cloudFlare(identity string, src netx.Sources) runner.EngineMaker {
	look := lookup(src)
	return runner.EngineMaker{
		Code:    cloudflare.Code,
		Version: cloudflare.EngineVersion,
		Make: func(speedconf.Settings) (speed.Engine, error) {
			return cloudflare.New(cloudflare.Deps{
				Random:    kernrand.Read,
				UserAgent: identity,
				Resolve: func(ctx context.Context, host string) ([]netip.Addr, error) {
					return look(ctx, "ip", host)
				},
				RmemMax: func() (uint64, bool) {
					n, ok := tcpRmemMax()
					return uint64(max(n, 0)), ok
				},
			})
		},
		Bounds: func(speedconf.Settings) (time.Duration, uint64) {
			n, _ := tcpRmemMax()
			return cloudflare.RunBound(), cloudflare.Overshoot(uint64(max(n, 0)))
		},
	}
}

func ndt7Engine(identity string, src netx.Sources) runner.EngineMaker {
	look := lookup(src)
	return runner.EngineMaker{
		Code:    ndt7.Code,
		Version: ndt7.EngineVersion,
		Make: func(speedconf.Settings) (speed.Engine, error) {
			return ndt7.New(ndt7.Deps{
				Random:    kernrand.Read,
				UserAgent: identity,
				Resolve: func(ctx context.Context, host string) ([]netip.Addr, error) {
					return look(ctx, "ip", host)
				},
			})
		},
		Bounds: func(speedconf.Settings) (time.Duration, uint64) {
			return ndt7.RunBound(), ndt7.Overshoot()
		},
	}
}

// lookup resolves a name through the name servers resolv.conf names at the moment of the
// lookup (the file may change while the daemon runs); none is an error, never the loopback.
func lookup(src netx.Sources) runner.LookupFunc {
	return func(ctx context.Context, network, host string) ([]netip.Addr, error) {
		servers, err := netx.Nameservers(src)
		if err != nil {
			return nil, err
		}
		res, err := netx.NewResolver(netx.Dialer{}, servers)
		if err != nil {
			return nil, err
		}
		return res.Lookup(ctx, network, host)
	}
}

// fastComConfig is REQ-CL-0075 (Q-27): the transfers go over TLS where the CPU has AES
// instructions and over plain HTTP where it has none. Measured 2026-12-03 on the same line: the
// Pi 4 (Cortex-A72, no AES) reached 292 Mbit/s down over TLS at 240 % CPU, the x86-64 laptop
// (AES-NI) 929 over TLS; Python's fastcom.py made the same choice for the Pi (USE_TLS = False,
// TLS 77-88 % CPU at 910 Mbit/s). The token and the API request stay on HTTPS either way.
func fastComConfig(hasAES bool) fastcom.Config {
	return fastcom.Config{PlainHTTP: !hasAES}
}

// aesHardware says whether this CPU has the instructions Go's AES-GCM uses (x86-64: AES-NI and
// PCLMULQDQ; arm64: AES and PMULL). Any other architecture counts as without.
func aesHardware() bool {
	return cpu.X86.HasAES && cpu.X86.HasPCLMULQDQ || cpu.ARM64.HasAES && cpu.ARM64.HasPMULL
}

// routedResolve is the runner's name lookup for iPerf3 servers (LOGFIX 7c; before it was not
// set and every named server was dns_failed): IPv4 first, then IPv6, each only when the box has
// a default route of that family. A name that has addresses only in an unrouted family is
// runner.ErrNoRoute, not a DNS failure.
func routedResolve(look runner.LookupFunc, route func(family int) (string, error)) runner.ResolveFunc {
	families := []struct {
		network string
		family  int
	}{{"ip4", 4}, {"ip6", 6}}
	return func(ctx context.Context, host string) ([]netip.Addr, error) {
		var unrouted []string
		var last error
		for _, f := range families {
			if _, err := route(f.family); err != nil {
				unrouted = append(unrouted, f.network)
				continue
			}
			addrs, err := look(ctx, f.network, host)
			if err == nil && len(addrs) > 0 {
				return addrs, nil
			}
			last = err
		}
		for _, network := range unrouted {
			if addrs, err := look(ctx, network, host); err == nil && len(addrs) > 0 {
				return nil, runner.ErrNoRoute
			}
		}
		if last == nil {
			last = errors.New("fulld: the name has no address")
		}
		return nil, last
	}
}
