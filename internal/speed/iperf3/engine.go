// Package iperf3 is the iPerf3 speed engine (package M-09a, brief M-09 3.2-3.8): it checks a
// plan, runs the client of internal/speed/iperf3/client once per direction (download first,
// then upload, with Python's pause and one retry of the upload), tries at most two further
// ports of a listed range after a busy answer, refuses impossible results, stops at the byte
// budget, records the process CPU time, and maps everything to a speed.Result with its record.
//
// It implements speed.Engine for the runner (M-04). The public server list, server names and
// the local server are not here (M-09b, M-09c). On the router (RT-1043) only the net package is
// used: no net/http, no TLS, no crypto/rand; the cookie and the payload seed come from the
// injected random source (internal/statefile/kernrand).
package iperf3

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"time"

	"nmb/internal/speed"
	"nmb/internal/speed/iperf3/client"
)

// Code is the engine's code (F-04b 3.4 engine list).
const Code = "iperf3"

// EngineVersion is the version of this engine's record format.
const EngineVersion = "m09a.1"

// Limits bound what a plan may ask and what a run may hold in memory.
type Limits struct {
	MaxStreams  int
	MaxDuration time.Duration
	BlockSize   int // bytes per write of an upload stream
	RecvBuffer  int // bytes per read of a download stream
	MaxResults  int // the largest result frame read from a server
	// RecvMemBudget is the kernel receive memory all download streams together may hold
	// (spec/vectors/speed/iperf3-recv-window.json); 0 leaves SO_RCVBUF to the kernel's autotuning.
	RecvMemBudget int
}

// DefaultLimits are the brief's limits for the PC and the Pi (brief M-09 3.2, 7.7).
func DefaultLimits() Limits {
	return Limits{MaxStreams: 16, MaxDuration: 60 * time.Second, BlockSize: 128 << 10, RecvBuffer: 64 << 10, MaxResults: 256 << 10}
}

// RouterLimits are the limits of the 32 MiB router (5 MiB soft memory limit, 9 MiB data
// limit, one CPU): at most 4 streams of 32 KiB buffers, 15 s, results up to 64 KiB (decision
// D4 of docs/briefs/M-09a-notes.md, from the measured heap per stream). The download streams'
// receive buffers autotune (RecvMemBudget 0) under the ceiling the package ships in
// /etc/sysctl.d/90-nmb-rmem.conf (net.ipv4.tcp_rmem max 256 KiB since RTHTTPS, tcp_mem 1 MiB in all; 512 KiB
// lifted a 22 ms download from 19.87 to 31.79 Mbit/s on the real router), and autotuning takes the
// memory only while the rate needs it, which a fixed SO_RCVBUF (FIX-rcvbuf round 1) held for
// every download, and is not clamped by net.core.rmem_max (180224 there) as SO_RCVBUF is.
func RouterLimits() Limits {
	return Limits{MaxStreams: 4, MaxDuration: 15 * time.Second, BlockSize: 32 << 10, RecvBuffer: 32 << 10, MaxResults: 64 << 10}
}

// Deps are what the engine uses from outside.
type Deps struct {
	Random  func([]byte) error               // kernel random bytes (kernrand.Read)
	CPUTime func() (time.Duration, bool)     // the process CPU time; nil: getrusage
	CPUs    int                              // CPUs the process can use; 0: min(GOMAXPROCS, NumCPU)
	Version string                           // the own identity, NetworkMeasureBox/<version>
	TCPInfo func(any) (client.TCPInfo, bool) // nil: getsockopt (tests replace it)
	SockBuf client.SockBufFunc               // nil: setsockopt/getsockopt SO_RCVBUF (tests replace it)
	// RecvCeiling reads the autotuning ceiling of a receive buffer (net.ipv4.tcp_rmem max,
	// ParseTCPRmem) at the start of an autotuned download; nil: not known, the window_limited
	// flag of an autotuned download is then absent.
	RecvCeiling func() (int, bool)
}

// Engine is the iPerf3 engine.
type Engine struct {
	deps   Deps
	limits Limits
}

// New checks the dependencies and limits and returns the engine.
func New(deps Deps, limits Limits) (*Engine, error) {
	if deps.Random == nil {
		return nil, errors.New("iperf3: no random source")
	}
	if deps.Version == "" || len(deps.Version) > 64 {
		return nil, fmt.Errorf("iperf3: identity of %d bytes", len(deps.Version))
	}
	if limits.MaxStreams < 1 || limits.MaxDuration < time.Second || limits.RecvMemBudget < 0 {
		return nil, fmt.Errorf("iperf3: limits %+v", limits)
	}
	if deps.CPUTime == nil {
		deps.CPUTime = processCPUTime
	}
	if deps.CPUs <= 0 {
		deps.CPUs = min(runtime.GOMAXPROCS(0), runtime.NumCPU())
	}
	return &Engine{deps: deps, limits: limits}, nil
}

// Code is "iperf3".
func (e *Engine) Code() string { return Code }

// Run runs one request (brief M-09 3.2). The error is only for a request without its dialer or
// clock; every other outcome is the Result with its Reason.
func (e *Engine) Run(ctx context.Context, req speed.Request) (speed.Result, error) {
	if req.Dial == nil || req.Clock == nil {
		return speed.Result{}, errors.New("iperf3: request without dialer or clock")
	}
	rec := newRecord(req)
	if reason, detail := e.checkPlan(req); reason != "" {
		rec.Refusal = detail
		return finish(speed.Result{Reason: reason}, rec), nil
	}
	if !req.Budget.Decided {
		return finish(speed.Result{Reason: speed.ReasonBudgetUndecided}, rec), nil
	}
	cpu := startCPU(e.deps, req.Clock)
	r := &run{e: e, req: req, rec: rec}
	r.directions(ctx)
	res := r.result()
	res.CPU = cpu.stop()
	rec.CPU = cpuRecord(res.CPU)
	return finish(res, rec), nil
}
