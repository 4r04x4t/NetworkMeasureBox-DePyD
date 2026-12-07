//go:build router

package main

import (
	"context"
	"net/netip"
	"runtime/debug"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/fetchspool"
	"nmb/internal/netx"
	"nmb/internal/speed"
	"nmb/internal/speed/brokered"
	"nmb/internal/speed/librespeed"
	"nmb/internal/speed/memguard"
	"nmb/internal/speed/runner"
	"nmb/internal/statefile/kernrand"
)

// resolveDirect looks a server's name up with netx's own stub over UDP, at the name servers of
// resolv.conf (package RTPARITY: Go's resolver does not fit the router).
func resolveDirect(ctx context.Context, host string) ([]netip.Addr, error) {
	servers, err := netx.Nameservers(netx.SystemSources())
	if err != nil {
		return nil, err
	}
	return netx.LookupDirect(ctx, servers, host, kernrand.Read)
}

// libreSpeed is M-17's engine on the router (package RTPARITY): plain HTTP only, to the bundled
// servers that answered over HTTP and to the owner's own servers; the public list is HTTPS and
// is not fetched. A person's job runs it after the iPerf3 servers.
func libreSpeed(version string) *runner.EngineMaker {
	conf := func(st speedconf.Settings) librespeed.Config {
		c := librespeed.FromSettings(st.Speedtest.LibreSpeed)
		c.AllowHTTP, c.ListURL = true, ""
		return c
	}
	return &runner.EngineMaker{
		Code:    librespeed.Code,
		Version: librespeed.EngineVersion,
		Make: func(st speedconf.Settings) (speed.Engine, error) {
			return guarded(librespeed.New(librespeed.Deps{Random: kernrand.Read, Version: version}, conf(st)))
		},
		Bounds: func(st speedconf.Settings) (time.Duration, uint64) {
			c := conf(st)
			return librespeed.RunBound(c), librespeed.Overshoot(c)
		},
	}
}

// guarded puts a made engine under the router's memory guard (package RTMEM): a test is refused,
// scaled down or stopped by MemAvailable, never left to take the router's last memory.
func guarded(e speed.Engine, err error) (speed.Engine, error) {
	if err != nil {
		return nil, err
	}
	return memguard.New(e, memguard.RouterLimits(), nil)
}

// Settling before each further engine of a person's job (RTFIX3, fault 6).
const (
	settleMax   = 20 * time.Second
	settleEvery = time.Second
)

// settle gives the last engine's heap back to the system and waits, at most settleMax, until
// MemAvailable is at the guard's start level again, so the next engine does not start into a
// router whose page cache is still being pushed out. The engine's own guard decides after it.
func settle(ctx context.Context, free func(), avail memguard.ReadFunc, every, most time.Duration) {
	free()
	ctx, cancel := context.WithTimeout(ctx, most)
	defer cancel()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if a, err := avail(); err == nil && a >= memguard.RouterLimits().Start {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// settleRouter is settle with the runtime's and the kernel's own figures.
func settleRouter(ctx context.Context) {
	settle(ctx, debug.FreeOSMemory, memguard.ProcAvailable, settleEvery, settleMax)
}

// brokerBound is the most time of a brokered test: the page flow and two fetches, each under
// the broker's own 60 s cap.
const brokerBound = 3 * time.Minute

// brokeredEngines are Cloudflare and fast.com through the HTTPS broker (package RTHTTPS-2):
// download only, counted and dropped by the broker, timed from /proc/uptime (lower precision),
// under the memory guard like LibreSpeed.
func brokeredEngines() []*runner.EngineMaker {
	// One look for the broker's status a second (RTFIX3: 200 ms woke nmbd five times a second
	// while the router thrashed; the time of a fetch is the broker's, not this poll's).
	spool := fetchspool.Client{Dir: fetchspool.DefaultDir, Poll: time.Second}
	maker := func(code string, mk func(brokered.Fetcher) *brokered.Engine) *runner.EngineMaker {
		return &runner.EngineMaker{
			Code: code, Version: brokered.Version, Direction: speed.DirectionDown,
			Make: func(speedconf.Settings) (speed.Engine, error) { return guarded(mk(spool), nil) },
			Bounds: func(speedconf.Settings) (time.Duration, uint64) {
				return brokerBound, 2 * brokered.MaxBytes
			},
		}
	}
	return []*runner.EngineMaker{
		maker(brokered.CodeCloudflare, brokered.NewCloudflare),
		maker(brokered.CodeFastcom, brokered.NewFastcom),
	}
}
