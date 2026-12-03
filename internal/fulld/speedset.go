//go:build !router

package fulld

import (
	"context"
	"net/netip"
	"runtime/debug"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/netx"
	"nmb/internal/speed"
	"nmb/internal/speed/cloudflare"
	"nmb/internal/speed/librespeed"
	"nmb/internal/speed/runner"
	"nmb/internal/statefile/kernrand"
)

// The general build's engine set beside iPerf3 (package M-04c, brief M-04c R10): LibreSpeed,
// made per job from the settings read for it, as --speedtest-direct makes it. Its server names
// are resolved through the daemon's resolver (netx.Resolver over resolv.conf's name servers);
// iPerf3's resolution stays as it is (the orchestrator's decision).

// engineSet is the set: every engine is made per job, so none is missing at the start.
func engineSet(read func() (*debug.BuildInfo, bool), src netx.Sources) runner.GeneralOptions {
	return runner.GeneralOptions{
		Engines: []runner.EngineMaker{libreSpeed(Identity(read)), cloudFlare(Identity(read), src)},
		Lookup:  lookup(src),
	}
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
