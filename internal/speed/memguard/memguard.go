// Package memguard keeps a speed test from taking the router's last memory (package RTMEM).
//
// On the TL-WR1043ND v1 (24.9 MB of RAM, no swap) an iPerf3 test with two streams let the
// hardware watchdog reset the router: the Go heap stayed under 1 MiB (measured under qemu-mips),
// but the kernel's TCP buffers of the streams grew with autotuning and pushed the page cache,
// nmbd's own code from squashfs with it, out of RAM until the system livelocked. Kernel memory
// is not under GOMEMLIMIT, so the guard watches MemAvailable itself: below Start a run is
// refused, the streams are cut to what MemAvailable pays for, and a run that drops it under
// Floor is stopped. Both outcomes carry the reason memory_low.
package memguard

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"nmb/internal/speed"
)

// Limits are the guard's thresholds in bytes of MemAvailable and its polling interval.
type Limits struct {
	Start     int64 // a run starts only at or above this
	Floor     int64 // a run is stopped below this
	PerStream int64 // MemAvailable above Start that each stream beyond the first needs
	Every     time.Duration
}

// RouterLimits are the TL-WR1043ND v1's (docs/manual/router-tplink.md): with its idle
// MemAvailable of about 6.7 MB one stream runs; two need 7 MiB.
func RouterLimits() Limits {
	return Limits{Start: 5 << 20, Floor: 3 << 20, PerStream: 2 << 20, Every: 250 * time.Millisecond}
}

// ReadFunc returns MemAvailable in bytes.
type ReadFunc func() (int64, error)

// Engine runs an inner engine under the guard.
type Engine struct {
	inner speed.Engine
	lim   Limits
	read  ReadFunc
}

// New wraps inner; read is nil for /proc/meminfo.
func New(inner speed.Engine, lim Limits, read ReadFunc) (*Engine, error) {
	if inner == nil || lim.Floor <= 0 || lim.Start < lim.Floor || lim.PerStream <= 0 || lim.Every <= 0 {
		return nil, errors.New("memguard: engine or limits not usable")
	}
	if read == nil {
		read = ProcAvailable
	}
	return &Engine{inner: inner, lim: lim, read: read}, nil
}

// Code is the inner engine's code.
func (e *Engine) Code() string { return e.inner.Code() }

// Run refuses, scales or stops the inner run by MemAvailable. A MemAvailable that cannot be
// read refuses the run: the guard fails closed.
func (e *Engine) Run(ctx context.Context, req speed.Request) (speed.Result, error) {
	avail, err := e.read()
	if err != nil || avail < e.lim.Start {
		return speed.Result{Reason: speed.ReasonMemoryLow}, nil
	}
	// A plan of 0 streams is the engine's own default (LibreSpeed: 6), which the guard did not
	// cut before RTFIX3; it gets what MemAvailable pays for as well.
	if allowed := e.streams(avail); req.Plan.Streams == 0 || req.Plan.Streams > allowed {
		req.Plan.Streams = allowed
	}
	inner, cancel := context.WithCancel(ctx)
	defer cancel()
	var low atomic.Bool
	var wg sync.WaitGroup
	done := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		e.watch(done, &low, cancel)
	}()
	res, err := e.inner.Run(inner, req)
	close(done)
	wg.Wait()
	if low.Load() && ctx.Err() == nil {
		res.Reason = speed.ReasonMemoryLow
	}
	return res, err
}

// streams is how many streams avail pays for (at least one: avail is at or above Start).
func (e *Engine) streams(avail int64) int {
	extra := (avail - e.lim.Start) / e.lim.PerStream
	return int(min(extra, 64)) + 1
}

// watch polls MemAvailable until done; under Floor (or unreadable) it marks low and cancels.
func (e *Engine) watch(done <-chan struct{}, low *atomic.Bool, cancel context.CancelFunc) {
	t := time.NewTicker(e.lim.Every)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-t.C:
		}
		if a, err := e.read(); err != nil || a < e.lim.Floor {
			low.Store(true)
			cancel()
			return
		}
	}
}

// meminfoPath is the kernel's memory figures.
const meminfoPath = "/proc/meminfo"

// maxMeminfo bounds the read (the file is about 1.3 KiB).
const maxMeminfo = 16 << 10

// ProcAvailable reads MemAvailable from /proc/meminfo.
func ProcAvailable() (int64, error) {
	b, err := readBounded(meminfoPath, maxMeminfo)
	if err != nil {
		return 0, err
	}
	return ParseAvailable(b)
}

// errNoAvailable: the text has no usable MemAvailable line.
var errNoAvailable = errors.New("memguard: no MemAvailable in meminfo")

// ParseAvailable finds "MemAvailable: N kB" and returns N KiB in bytes.
func ParseAvailable(b []byte) (int64, error) {
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := bytes.Fields(sc.Bytes())
		if len(f) != 3 || string(f[0]) != "MemAvailable:" || string(f[2]) != "kB" {
			continue
		}
		n, err := strconv.ParseInt(string(f[1]), 10, 64)
		if err != nil || n < 0 || n > 1<<40 {
			return 0, errNoAvailable
		}
		return n << 10, nil
	}
	return 0, errNoAvailable
}
