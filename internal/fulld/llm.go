//go:build !router

package fulld

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sync"
	"syscall"

	"nmb/internal/clock"
	"nmb/internal/config/schema"
	"nmb/internal/netdsvc"
	"nmb/internal/report/llmbundle"
	"nmb/internal/speed/runner"
	"nmb/internal/store/sqlite"
	"nmb/internal/trace"
	"nmb/internal/web/api/devlog"
)

// The AI summary's parts on the box (package LLMB): the files of /proc and /sys read bounded,
// the history database, the settings, the links, the LAN devices of nmb-netd, the owner's
// latest traceroute, and the active probes (the traceroute's datagram prober for the MTR, the
// ICMP echo socket for the path MTU, UDP for STUN and DNS). Nothing starts a program.

// llmLive holds the builder once the diagnostics area is built, and the traceroute service the
// web server made; the bot's /ai and the web route share them.
type llmLive struct {
	mu sync.Mutex
	b  *llmbundle.Builder
	tr *trace.Service
}

func (l *llmLive) setBuilder(b *llmbundle.Builder) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.b = b
	l.mu.Unlock()
}

func (l *llmLive) setTrace(s *trace.Service) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.tr = s
	l.mu.Unlock()
}

// make is one bundle; false without a builder.
func (l *llmLive) make(ctx context.Context, fresh bool) (string, bool, error) {
	if l == nil {
		return "", false, nil
	}
	l.mu.Lock()
	b := l.b
	l.mu.Unlock()
	if b == nil {
		return "", false, nil
	}
	text, err := b.Make(ctx, llmbundle.Options{Fresh: fresh})
	return text, true, err
}

// latestTrace is the owner's latest traceroute.
func (l *llmLive) latestTrace(context.Context) (llmbundle.TraceRun, bool) {
	l.mu.Lock()
	s := l.tr
	l.mu.Unlock()
	if s == nil {
		return llmbundle.TraceRun{}, false
	}
	snap, ok := s.Latest()
	if !ok {
		return llmbundle.TraceRun{}, false
	}
	run := llmbundle.TraceRun{Target: snap.Target, Address: snap.Address, Started: snap.StartedTS}
	for _, h := range snap.Hops {
		run.Hops = append(run.Hops, llmbundle.TraceHop{N: h.N, IP: h.IP, Type: h.Type, RTTms: h.RTTms, Sent: h.Sent, Lost: h.Lost})
	}
	return run, true
}

// osFiles reads the machine's files, each bounded.
type osFiles struct{}

func (osFiles) Read(path string, max int) ([]byte, error) {
	f, err := os.Open(path) // #nosec G304 -- fixed /proc, /sys and /etc paths; interface names are checked
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, int64(max)))
}

func (osFiles) Glob(pattern string) ([]string, error) { return filepath.Glob(pattern) }

// llmDiskPlaces are the folders whose file system is reported: /var first, which holds the
// box's data (on an image system root is a small read-only image, composefs on Fedora Atomic),
// then root.
func llmDiskPlaces() []string { return []string{"/var", "/"} }

// Disk is the first of llmDiskPlaces with a size: its total and free bytes (fstatfs on its
// descriptor).
func (osFiles) Disk() (uint64, uint64, error) {
	err := errors.New("no file system with a size")
	for _, p := range llmDiskPlaces() {
		var total, free uint64
		if total, free, err = diskOf(p); err == nil && total > 0 {
			return total, free, nil
		}
	}
	return 0, 0, err
}

func diskOf(path string) (uint64, uint64, error) {
	f, err := os.Open(path) // #nosec G304 -- a fixed folder of llmDiskPlaces
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = f.Close() }()
	var st syscall.Statfs_t
	if err := syscall.Fstatfs(int(f.Fd()), &st); err != nil { // #nosec G115 -- a descriptor fits an int
		return 0, 0, err
	}
	bs := uint64(st.Bsize) // #nosec G115 -- a block size is positive
	return uint64(st.Blocks) * bs, uint64(st.Bavail) * bs, nil
}

// llmLinks are the kernel's links with their addresses.
func llmLinks() ([]llmbundle.Link, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := make([]llmbundle.Link, 0, len(ifs))
	for _, i := range ifs {
		l := llmbundle.Link{Name: i.Name, Index: i.Index, MTU: i.MTU, Up: i.Flags&net.FlagUp != 0}
		if as, err := i.Addrs(); err == nil {
			l.Addrs = llmPrefixes(as)
		}
		out = append(out, l)
	}
	return out, nil
}

func llmPrefixes(as []net.Addr) []netip.Prefix {
	var out []netip.Prefix
	for _, a := range as {
		n, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		if p, ok := netip.AddrFromSlice(n.IP); ok {
			ones, _ := n.Mask.Size()
			out = append(out, netip.PrefixFrom(p.Unmap(), ones))
		}
	}
	return out
}

// llmDevices are nmb-netd's LAN devices.
func llmDevices(dial netdsvc.Dial, clk clock.Clock) func(ctx context.Context) ([]llmbundle.Device, error) {
	return func(ctx context.Context) ([]llmbundle.Device, error) {
		l, err := netdsvc.CallLAN(ctx, dial, clk, netdsvc.OpLANDevices)
		if err != nil {
			return nil, err
		}
		out := make([]llmbundle.Device, 0, len(l.Devices))
		for _, d := range l.Devices {
			out = append(out, llmbundle.Device{IP: d.IP, MAC: d.MAC, Vendor: d.Vendor, Name: d.Name, Link: d.Link})
		}
		return out, nil
	}
}

// llmProbes are the active probes of a fresh summary.
func llmProbes(clk clock.Clock, run *runner.Runner) llmbundle.Probes {
	open := trace.LinuxOpener(clk)
	p := llmbundle.Probes{
		MTR: func(ctx context.Context, dst netip.Addr) (llmbundle.MTRResult, error) {
			return llmbundle.MTR(ctx, open, dst, llmbundle.MTRCycles)
		},
		PMTU: func(ctx context.Context, dst netip.Addr) (llmbundle.PMTUResult, error) {
			return llmbundle.PMTU(ctx, clk, dst)
		},
		STUN: func(ctx context.Context) (llmbundle.STUNResult, error) { return llmbundle.STUN(ctx, clk.Wall) },
		DNS:  llmbundle.DNSAsk, Intercept: llmbundle.Intercept,
	}
	if run != nil {
		p.Busy = run.Busy
	}
	return p
}

// llmClass is a settings key's schema class.
func llmClass(t *schema.Table) func(string) (string, bool) {
	return func(name string) (string, bool) {
		k, ok := t.Lookup(name)
		return string(k.Class), ok
	}
}

// llmDeps are the summary's parts beside the warnings (the diagnostics area gives those).
func (p Places) llmDeps(clk clock.Clock, run *runner.Runner, db *sqlite.Store, dial netdsvc.Dial, warnings func(context.Context) []string) llmbundle.Deps {
	src, ws, keys := p.speedconfSource(), p.webSettings(), schema.Load()
	d := llmbundle.Deps{Clock: clk, Files: osFiles{}, Links: llmLinks, Version: Identity(debug.ReadBuildInfo), Arch: runtime.GOARCH,
		Services: func(ctx context.Context) map[string]string {
			m, _ := p.servicesDiag(clk)(ctx).(map[string]string)
			return m
		},
		Settings: func(context.Context) (llmbundle.Settings, error) {
			root, err := rootText(src)
			if err != nil {
				return llmbundle.Settings{}, err
			}
			over, err := overrideText(ws)
			return llmbundle.Settings{Root: root, Override: over, Class: llmClass(keys)}, err
		},
		Warnings: warnings, Devices: llmDevices(dial, clk), Trace: p.llm.latestTrace, Probes: llmProbes(clk, run),
		Geo: newLLMGeo().Get, Reg: kernelReg(dial, clk)}
	if db != nil {
		d.History = llmHistory(db)
	}
	return d
}

// llmText is the web route's summary: busy and missing parts as the area's errors.
func (p Places) llmText(ctx context.Context, fresh bool) (string, error) {
	text, ok, err := p.llm.make(ctx, fresh)
	switch {
	case errors.Is(err, llmbundle.ErrBusy):
		return "", devlog.ErrLLMBusy
	case err != nil:
		return "", err
	case !ok:
		return "", errors.New("no AI summary builder")
	}
	return text, nil
}
