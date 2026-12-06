//go:build !router

package fulld

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"time"

	"nmb/internal/clock"
	"nmb/internal/identity"
	"nmb/internal/netdsvc"
	"nmb/internal/ooklasvc"
	"nmb/internal/routerd"
	"nmb/internal/update"
	"nmb/internal/web/api/boxinfo"
	"nmb/internal/web/server"
)

// "This box" (package BOXINFO): the facts of the box for the dashboard's card and the header,
// gathered by nmbd from /proc, /sys, /etc/os-release, its data folder, the kernel's addresses,
// nmb-netd's status and the services' sockets. No MAC address and nothing secret.

// The service names and states of the answer.
const (
	stateRunning      = "running"
	stateStopped      = "stopped"
	stateNotAnswering = "not_answering"
	// serviceBound bounds one service's socket check.
	serviceBound = time.Second
	// botRunDir is nmb-bot.service's RuntimeDirectory: systemd makes it at the start and removes
	// it at the stop (packaging/systemd/nmb-bot.service).
	botRunDir = "/run/nmb-bot"
	// boxNameKey is the box group's key of the box's name (also [system] box_id of nmb.conf).
	boxNameKey = "system.box_id"
)

// boxName is the box's name: the owner's (box group), else root's [system] box_id ("" none).
func (p Places) boxName() string {
	if v := (boxConf{p}).stored()[boxNameKey]; v != "" {
		return v
	}
	return collectorStore{p}.rootSection(systemSection)["box_id"]
}

// boxGatherer is what Gather reads; the fields are the product's in boxInfoArea, a test's own.
type boxGatherer struct {
	p        Places
	files    boxinfo.Files
	started  time.Time
	clk      clock.Clock
	netd     netdsvc.Dial
	links    func() ([]linkAddrs, error)
	lanFile  string
	services []serviceCheck
	build    func() (*debug.BuildInfo, bool)
}

// serviceCheck is one service's state check.
type serviceCheck struct {
	name  string
	state func(ctx context.Context) string
	last  func() string // nil: the service has no last attempt to tell
}

// summary is the state with the last attempt in brackets when it did not end well (the AI
// summary's and the diagnostics' one line per service).
func (c serviceCheck) summary(ctx context.Context) string {
	s := c.state(ctx)
	if c.last == nil {
		return s
	}
	if l := c.last(); l != "" {
		s += " (" + l + ")"
	}
	return s
}

// socketState: running when the socket takes a connection; stopped when it is not there;
// not_answering otherwise.
func (p Places) socketState(clk clock.Clock, path string) func(ctx context.Context) string {
	return func(ctx context.Context) string {
		if !p.ServiceSockets {
			return stateStopped
		}
		ctx, cancel := clk.WithTimeout(ctx, serviceBound)
		defer cancel()
		var d net.Dialer
		c, err := d.DialContext(ctx, "unix", path)
		if err == nil {
			_ = c.Close()
			return stateRunning
		}
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
			return stateStopped
		}
		return stateNotAnswering
	}
}

// dirState: running while the folder is there (a unit's RuntimeDirectory).
func dirState(path string) func(context.Context) string {
	return func(context.Context) string {
		if st, err := os.Stat(path); err == nil && st.IsDir() {
			return stateRunning
		}
		return stateStopped
	}
}

// productServices are the services of the general build in the card's order.
func (p Places) productServices(clk clock.Clock) []serviceCheck {
	upd := filepath.Join(p.StateRoot, folderName, updateFolder)
	return []serviceCheck{
		{name: "nmbd", state: func(context.Context) string { return stateRunning }},
		{name: "netd", state: p.socketState(clk, netdsvc.SocketPath)},
		{name: "adblock", state: p.socketState(clk, adblockSocket)},
		{name: "wg", state: p.socketState(clk, wgSocket)},
		{name: "bot", state: dirState(botRunDir)},
		{name: "ookla", state: p.socketState(clk, ooklasvc.SocketPath)},
		{name: "update", state: func(context.Context) string { return update.ReadStatus(upd).Service() },
			last: func() string { return update.ReadStatus(upd).Last() }},
	}
}

// boxInfoArea registers box.info (owner only, read only).
func (p Places) boxInfoArea(clk clock.Clock, withNet bool) area {
	g := &boxGatherer{p: p, files: boxinfo.System(), started: clk.Wall(), clk: clk, services: p.productServices(clk),
		build: debug.ReadBuildInfo, lanFile: netdsvc.LANFile}
	if withNet {
		g.netd, g.links = netdDial, kernelLinks
	}
	return func(srv *server.Server, _ routerd.GeneralParts) error {
		a, err := boxinfo.New(boxinfo.Deps{Gather: g.Gather, Clock: clk})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}

// Gather builds one answer; the slow parts (nmb-netd, the sockets, the folder walk) run at once.
func (g *boxGatherer) Gather(ctx context.Context) boxinfo.Info {
	f := g.files
	in := boxinfo.Info{Hostname: f.Hostname(), Model: f.Model(), Arch: runtime.GOARCH, Cores: runtime.NumCPU(),
		OS: f.OS(), Kernel: f.Kernel(), BoxUptimeS: f.Uptime(), CPUTempC: f.CPUTemp()}
	in.RAMTotal, in.RAMAvailable = f.Memory()
	in.Name = g.p.boxName()
	if in.Name == "" {
		in.Name = in.Hostname
	}
	in.Version, in.Commit, in.CommitTS = buildFacts(g.build)
	if up := g.clk.Wall().Sub(g.started); up > 0 {
		in.NmbdUptimeS = int64(up / time.Second)
	}
	in.BoxID = identity.Resolve(boxFiles{collectorStore{g.p}}, identity.Facts{}, rand.Reader).ID // read only: never made here
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		in.Disk = boxinfo.DiskOf(filepath.Join(g.p.StateRoot, folderName))
	}()
	go func() {
		defer wg.Done()
		in.Mode, in.Addresses = g.network(ctx)
	}()
	go func() {
		defer wg.Done()
		in.Services = g.serviceStates(ctx)
	}()
	wg.Wait()
	return in
}

// serviceStates checks every service at once.
func (g *boxGatherer) serviceStates(ctx context.Context) []boxinfo.Service {
	out := make([]boxinfo.Service, len(g.services))
	var wg sync.WaitGroup
	for i, s := range g.services {
		wg.Go(func() {
			out[i] = boxinfo.Service{Name: s.name, State: s.state(ctx)}
			if s.last != nil {
				out[i].Last = s.last()
			}
		})
	}
	wg.Wait()
	return out
}

// network is nmb-netd's running mode and the box's addresses with their roles: wan (nmb-netd's
// WAN or measuring link), lan (router mode's LAN), tailscale, or other. Loopback and link-local
// addresses are left out; no MAC address is read.
func (g *boxGatherer) network(ctx context.Context) (string, []boxinfo.Address) {
	if g.links == nil {
		return "", nil
	}
	mode, wan := g.netdLinks(ctx)
	lan := lanLink(g.lanFile)
	ls, err := g.links()
	if err != nil {
		return mode, nil
	}
	var out []boxinfo.Address
	for _, l := range ls {
		role := linkRole(l.name, wan, lan)
		for _, a := range l.addrs {
			ip, ones, ok := ipNetOf(a)
			if !ok || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
				continue
			}
			out = append(out, boxinfo.Address{Role: role, Link: sanitize(l.name), Addr: netip.PrefixFrom(ip, ones).String()})
			if len(out) >= maxBoxAddrs {
				return mode, out
			}
		}
	}
	return mode, out
}

// maxBoxAddrs caps the address list of the box info.
const maxBoxAddrs = 64

// netdLinks is nmb-netd's active mode and its WAN and measuring links; empty when nmb-netd is
// not configured or not answering.
func (g *boxGatherer) netdLinks(ctx context.Context) (string, map[string]bool) {
	wan := map[string]bool{}
	if g.netd == nil {
		return "", wan
	}
	st, err := netdsvc.Read(ctx, g.netd, g.clk)
	if err != nil {
		return "", wan
	}
	var mode string
	if st.Mode != nil {
		mode = sanitize(st.Mode.Active)
	}
	if st.WAN != nil && st.WAN.Link != "" {
		wan[st.WAN.Link] = true
	}
	if st.Measuring.Link != "" {
		wan[st.Measuring.Link] = true
	}
	return mode, wan
}

// linkRole is a link's role: wan, lan, tailscale or other.
func linkRole(name string, wan map[string]bool, lan string) string {
	switch {
	case wan[name]:
		return "wan"
	case lan != "" && name == lan:
		return "lan"
	case strings.HasPrefix(name, "tailscale"):
		return "tailscale"
	}
	return "other"
}

// lanLink is the LAN link of nmb-netd's LAN file (router mode only; "" without it).
func lanLink(path string) string {
	b := readLimited(path, 4<<10)
	var v struct {
		Link string `json:"link"`
	}
	if b == nil || json.Unmarshal(b, &v) != nil {
		return ""
	}
	return v.Link
}

// readLimited is at most n bytes of a file, or nil.
func readLimited(path string, n int64) []byte {
	f, err := os.Open(path) // #nosec G304 -- nmb-netd's fixed LAN file
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	b := make([]byte, n)
	k, _ := f.Read(b)
	if k <= 0 || int64(k) >= n {
		return nil
	}
	return b[:k]
}

// buildFacts is the running build's version (the module's, "" when not stamped), commit (12
// characters) and commit time.
func buildFacts(read func() (*debug.BuildInfo, bool)) (string, string, *int64) {
	info, ok := read()
	if !ok || info == nil {
		return "", "", nil
	}
	version := info.Main.Version
	if version == "(devel)" {
		version = ""
	}
	var ts *int64
	for _, s := range info.Settings {
		if s.Key == "vcs.time" {
			if t, err := time.Parse(time.RFC3339, s.Value); err == nil {
				v := t.Unix()
				ts = &v
			}
		}
	}
	return sanitize(version), revision(read), ts
}
