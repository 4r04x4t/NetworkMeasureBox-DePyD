//go:build !router

// Package fulld builds what "nmbd --daemon" and its clients are given in the full profile (PC
// amd64, Raspberry Pi arm64, arm v7; package P-10a, brief docs/briefs/P-10a.md 2.3, 6): the
// places, the peers of the control socket, the probe, the outage engine, the speed foundation
// with its iPerf3 runner and the read-only web page, as values of package routerd, whose body
// serves both profiles (brief B2).
//
// It builds values and nothing else: it never calls routerd.Run or one of the clients, and it
// does not import package sandbox. The way into the daemon body stays in cmd/nmbd, behind
// sandbox.Require (TestOnlyValuesOfRouterd holds that here; cmd/nmbd's source tests hold the
// three statements there).
package fulld

import (
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"nmb/internal/obs/log"
	"nmb/internal/obs/svclog"

	"nmb/internal/clock"
	"nmb/internal/config/schema"
	"nmb/internal/netx"
	"nmb/internal/probe/echo"
	"nmb/internal/probe/engine"
	"nmb/internal/probe/sock"
	"nmb/internal/routerd"
	"nmb/internal/speed/iperf3"
	"nmb/internal/speed/runner"
	"nmb/internal/statefile"
	"nmb/internal/statefile/kernrand"
	"nmb/internal/upnpwan"
	"nmb/internal/web/gui"
	"nmb/internal/web/lite"
	"nmb/internal/web/login"
)

// ProfileName is the profile's code in the status record (details.profile).
const ProfileName = "full"

// The places of the full profile (brief 2.3; owner question Q2, default taken): a run folder
// and a state folder of their own name, apart from the Python version's /run/nmb and user nmb,
// so that both can run on one box. systemd makes both folders for the unit's user
// (RuntimeDirectory=nmbd with mode 0750, StateDirectory=nmbd with mode 0700:
// packaging/systemd/nmbd.service); the daemon makes neither.
const (
	runRoot    = "/run"
	stateRoot  = "/var/lib"
	folderName = "nmbd"
	confFolder = "/etc/nmb"
	webLogin   = "/etc/nmb/web-login"
	runMode    = 0o750
	stateMode  = 0o700
	// stateFileMode is the mode of every file in the state folder: the daemon's user alone.
	stateFileMode = 0o600
	// rootUID owns the roots, the settings and the login file.
	rootUID = 0
)

// The probe of the full profile (brief 6): the default of [probe] targets of
// spec/config/keys.json, the same four public resolvers as on the router, until the full build
// reads the probe keys of nmb.conf (C-01's reader is not wired here: declared gap); every
// 500 ms over a datagram ICMP socket, which needs no capability but net.ipv4.ping_group_range
// to cover the daemon's group (packaging/sysctl.d/90-nmbd-ping.conf).
const (
	probeTargets  = "1.1.1.1,8.8.8.8,9.9.9.9,185.222.222.222"
	probeInterval = 500 * time.Millisecond
	probeRcvBuf   = 32 << 10
	probeQueue    = 32
	// dataFileMax bounds one hour file of minute rows: an hour of 12 targets fits in one file
	// (the router's 15 KiB is its init script's limit, which a PC or Pi does not have).
	dataFileMax = 64 << 10
)

// StoreCode is the status code of the state folder as the place of the minute files, the
// outages and the speed test rows (probe_store, outage_store, results_store, usage_store): a
// folder on the machine's disk, not the router's USB stick.
const StoreCode = "disk"

// WebPort is the port of the read-only web page (owner question Q3, default taken): 8080, as
// on the router; the daemon holds no capability, so it cannot take a port below 1024.
const WebPort = 8080

// tcpRmemPath holds the kernel's receive-buffer autotuning limits.
const tcpRmemPath = "/proc/sys/net/ipv4/tcp_rmem"

// Places says where the daemon's folders and files are and whose they must be. System gives
// the product's; a test or the trace helper gives folders of its own.
type Places struct {
	// RunRoot and StateRoot hold the daemon's two folders, both named "nmbd"; ConfFolder holds
	// nmb.conf; WebLogin is the web page's password hash.
	RunRoot, StateRoot, ConfFolder, WebLogin string
	// log is the daemon's own structured log (brief C-03c), set by Deps; nil: none.
	log  *svclog.Svc
	fo   *ooklaFO      // the Ookla failover state (OOKLA-FAILOVER); nil: none
	dyn  *dyndnsLive   // the running DynDNS updater, for the bot's dyndns.status (BOTP); nil: none
	md   *diagLive     // the diagnostics Markdown of the web area, for the bot's /diag (GAPS-4)
	llm  *llmLive      // the AI summary, for the web route and the bot's /ai and /llm (LLMB)
	scen *scenarioLive // the guided self test's one runner (GAPS6 item 4)
	rl   *remoteLive   // the remote log sink and maintenance mode (AUDIT-2); nil: none; nil: none
	// TailscaleSocket is the system tailscaled's LocalAPI socket (N-15g); "": no Tailscale area and
	// no tailscale line in --status.
	TailscaleSocket string
	// AddonsRoot is the folder of the shipped add-on files (<lib>/addons; package ADDONS-FIX);
	// "": none are offered.
	AddonsRoot string
	// ServiceSockets: the "This box" card and the diagnostics dial the services' control
	// sockets (System sets it). Off in tests: a test run on an installed box would dial the
	// real sockets as an unlisted user and be logged as a refused peer (package LOGFIX item 2).
	ServiceSockets bool
	// Links: the daemon watches the kernel's links, addresses and routes (N-01b; record members
	// net_*, web area links.list) and nmbd --status adds its links section. Off in tests that
	// must not read the machine's links.
	Links bool
	// RootUID owns the two roots, the settings file and the login file (0 in the product).
	RootUID uint32
	// UID and GID are the daemon's user and group: they own the two folders, and GID reads the
	// login file. Known false: they could not be found; every folder is then refused.
	UID, GID uint32
	Known    bool
	// BotUID is the Telegram bot's user (nmb-bot), a peer of the component bot when BotKnown.
	BotUID   uint32
	BotKnown bool
	// Reason is why they are not known (a code of system.go); "" when they are.
	Reason string
}

// rootRule is what a root must be: its owner's, not writable by group or others.
func (p Places) rootRule() statefile.DirRule {
	return statefile.DirRule{UID: p.RootUID, GID: statefile.AnyGroup}
}

// Folder is the run folder: the root (/run) root-owned, the daemon's folder below it owned by
// the daemon's user with mode 0750 (REQ-AR-0048; F-04c 3.9.1). With an unknown user the
// folder's rule names the root's owner and mode 0700, which the unit's folder never has, so it
// is refused (run_dir_refused) and nothing else is opened.
func (p Places) Folder() routerd.Folder {
	rule := statefile.DirRule{UID: p.UID, GID: statefile.AnyGroup, Mode: runMode}
	if !p.Known {
		rule = statefile.DirRule{UID: p.RootUID, GID: statefile.AnyGroup, Mode: stateMode}
	}
	return routerd.Folder{Root: p.RunRoot, RootRule: p.rootRule(), Name: folderName, Rule: rule}
}

// stateRule is what the state folder must be: the daemon's, mode 0700, on persistent storage.
func (p Places) stateRule() statefile.DirRule {
	return statefile.DirRule{UID: p.UID, GID: statefile.AnyGroup, Mode: stateMode, Persistent: true}
}

// stateFolder is the daemon's state folder, where the root helper hands files over
// (/var/lib/nmbd: maint.SettingsDir); "" without a state root.
func (p Places) stateFolder() string {
	if p.StateRoot == "" {
		return ""
	}
	return filepath.Join(p.StateRoot, folderName)
}

// fileRule is the rule of the daemon's files in the state folder (max_bytes is the caller's).
func (p Places) fileRule() statefile.FileRule {
	return statefile.FileRule{UID: p.UID, GID: statefile.AnyGroup, Mode: stateFileMode}
}

// openState opens the state folder through its root, both checked, no link followed. It is an
// ordinary folder of the root file system, not a mounted stick: speedstore.Mount, which needs
// another device and vfat, is the router's (brief 2.3).
func (p Places) openState() (*statefile.Dir, error) {
	if !p.Known {
		return nil, &statefile.Error{Op: "open_root", File: "STATE", Reason: statefile.ReasonWrongOwner}
	}
	root, err := statefile.OpenRoot("STATE", p.StateRoot, p.rootRule())
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.Sub(folderName, p.stateRule())
}

// Peers is the uid table of the control socket (brief 2.3): the daemon's own user, root, and
// the Telegram bot's user when there is one (package S-11g; the bot may call status.get and
// the verbs of internal/routerd/botverbs_general.go); every other uid hosts nothing and is refused.
func (p Places) Peers() routerd.PeerTable {
	t := routerd.PeerTable{rootUID: routerd.RootComponent}
	if p.Known && p.UID != rootUID {
		t[p.UID] = routerd.Component
	}
	if p.Known && p.BotKnown && p.BotUID != rootUID && p.BotUID != p.UID {
		t[p.BotUID] = routerd.BotComponent
	}
	return t
}

// LoginOwner is who must own the web page's login file: root, and the daemon's group reads it
// (mode 0640), so the daemon cannot change its own password file.
func (p Places) LoginOwner() login.Owner {
	return login.Owner{UID: int(p.RootUID), GID: int(p.GID)}
}

// Deps wires the daemon body to the machine on the places p, without the signals (WithSignals).
// The clock is made inside the body from the boot source.
func Deps(p Places, stdout, stderr io.Writer) routerd.Deps {
	p.eraseMarkedHistory() // a factory reset's history erase (brief GAPS 1), before anything is opened
	useSystemZone()        // the CSVs' local time columns (SETUPCOL)
	p.log, stderr = openNmbdLog(p.RunRoot, stderr)
	var lg *log.Logger
	if p.log != nil {
		lg = p.log.Logger()
	}
	p.fo = newFailover(p.stateOpener(), lg) // the Ookla failover (OOKLA-FAILOVER), shared by the runner and the page
	p.dyn = &dyndnsLive{}                   // shared by the DynDNS area and the bot's summary (BOTP)
	p.md = &diagLive{}                      // shared by the diagnostics area and the bot's /diag (GAPS-4)
	p.llm = &llmLive{}                      // shared by the diagnostics area and the bot's /ai and /llm (LLMB)
	p.scen = &scenarioLive{}                // shared by the CLI's verbs and the web area (GAPS6 item 4)
	p.rl = &remoteLive{}                    // started by the collector area, used by the maintenance area (AUDIT-2)
	return routerd.Deps{
		Boot:            routerd.NewBootSource(),
		Folder:          p.Folder(),
		Stdout:          stdout,
		Stderr:          stderr,
		Pid:             os.Getpid(),
		ClockSynced:     routerd.ClockSynced,
		ClockSyncSource: routerd.ClockSyncSource,
		Profile:         ProfileName,
		Peers:           p.Peers(),
		Build:           debug.ReadBuildInfo,
		Memory:          routerd.ReadMemory,
		Redirect:        routerd.RedirectStderr,
		Durable:         routerd.Durable{Code: StoreCode, Required: true},
		Probe:           p.Probe(),
		Speed:           p.Speed(),
		Web:             p.Web(clock.New(nil, nil)),
	}
}

// WithSignals gives d the process's signals: SIGTERM, SIGINT and SIGQUIT stop the daemon.
func WithSignals(d routerd.Deps) routerd.Deps {
	d.Stop, d.Signals, _ = routerd.Signals()
	return d
}

// StatusDeps wires the status client: the same folder and boot source as the daemon's.
func StatusDeps(p Places, asJSON bool, stdout, stderr io.Writer) routerd.StatusDeps {
	to := colourStatus(asJSON, stdout, stderr)
	if sock := p.TailscaleSocket; sock != "" {
		to = &tailscaleOut{to: to, read: func() tsSummary { return readTailscale(sock, clock.New(nil, nil), os.Getuid() == 0) }, json: asJSON}
	}
	if p.Links {
		to = &linksOut{to: to, read: readLinks, json: asJSON}
	}
	out := &webLoginOut{to: to, state: p.WebLoginState, json: asJSON}
	return routerd.StatusDeps{Boot: routerd.NewBootSource(), Folder: p.Folder(), Out: out, Stderr: stderr, JSON: asJSON}
}

// ResultsDeps wires the client of --results and --outages.
func ResultsDeps(p Places, outages bool, stdout, stderr io.Writer) routerd.ResultsDeps {
	d := routerd.ResultsDeps{Folder: p.Folder(), Out: stdout, Stderr: stderr, Outages: outages}
	d.Offline = p.offline(outages)
	return d
}

// SpeedTestDeps wires the client of --speedtest and --speedtest-cancel: it asks the running
// daemon over its control socket.
func SpeedTestDeps(p Places, cancel bool, stdout, stderr io.Writer) routerd.SpeedDepsCLI {
	return routerd.SpeedDepsCLI{Folder: p.Folder(), Out: stdout, Stderr: stderr, Cancel: cancel}
}

// Targets is the default target list; nil when it does not parse (a build error, caught by
// TestProbeDefaults).
func Targets() []netip.Addr { return parseTargets(probeTargets) }

// parseTargets parses a comma list of addresses; one that is no address makes the whole list
// nothing (a list with a hole is never measured as if it were whole).
func parseTargets(list string) []netip.Addr {
	var out []netip.Addr
	for _, f := range strings.Split(list, ",") {
		a, err := netip.ParseAddr(f)
		if err != nil {
			return nil
		}
		out = append(out, a)
	}
	return out
}

// Probe is the probe's configuration: the minute files and the outage engine's state and list
// go to the state folder.
func (p Places) Probe() *routerd.ProbeConfig {
	targets := Targets()
	if targets == nil {
		return nil
	}
	file := p.fileRule()
	file.MaxBytes = dataFileMax
	cfg := &routerd.ProbeConfig{
		Targets:  targets,
		Interval: probeInterval,
		Open:     openEcho,
		Random:   kernrand.Read,
		Data:     routerd.DataPlace{Path: filepath.Join(p.StateRoot, folderName), Rule: p.stateRule(), File: file},
		Outage:   routerd.OutageConfig{Stick: p.openState, StickRule: p.fileRule()},
	}
	cfg.History = p.openHistory
	return cfg
}

// openEcho opens the echo socket.
func openEcho(f echo.Family, c clock.Clock) (engine.Conn, error) {
	return sock.Open(f, probeRcvBuf, probeQueue, c)
}

// Speed wires the settings reader, the result store in the state folder and the runner.
func (p Places) Speed() routerd.SpeedDeps {
	run := speedRun(debug.ReadBuildInfo, StateOpener{Open: p.openState, Rule: p.fileRule(), Root: p.StateRoot}, p.fo)
	run.General.Auto = autoConf{src: p.speedconfSource(), box: boxConf{p}, keys: schema.Load()}.read // package AUTO
	run.General.Uplink, run.General.PinDial = p.newUplinkConf().choose, pinDial                      // package G5c
	run.Setup = newSetupReader(netdDial).read                                                        // package SETUPCOL
	if best := p.bestPicker(clock.New(nil, nil)); best != nil {                                      // the composition root's real clock, as Web's
		run.General.Best = best // package MISCGAPS a
	}
	wan := &upnpwan.Reader{Clock: clock.New(nil, nil), Route: readProcRoute} // package GAPS-4: the gateway's WAN counters
	run.General.WAN = wan.Bytes
	return routerd.SpeedDeps{
		Enabled: true,
		// root's file with the web page's override over it (S-02d's settings area, S-02w)
		Config:    p.webSettings().Read,
		Stick:     p.openState,
		StickRule: p.fileRule(),
		Listening: p.listening(netx.SystemSources()),
		Run:       run,
	}
}

// listening counts the daemon's own listening network sockets in the socket tables of src.
func (p Places) listening(src netx.Sources) func() (int, error) {
	return func() (int, error) { return netx.ListeningSockets(src, p.UID) }
}

// engineDeps are the iPerf3 engine's parts: its cookie and payload seed from the kernel, the
// build's identity, and the kernel's receive-buffer ceiling read at the start of a download.
func engineDeps(read func() (*debug.BuildInfo, bool)) iperf3.Deps {
	return iperf3.Deps{Random: kernrand.Read, Version: Identity(read), RecvCeiling: tcpRmemMax}
}

// speedRun wires the speed-test runner: M-09a's iPerf3 engine with the limits of the PC and the
// Pi (GeneralLimits), its cookie and payload
// seed from the kernel, the unbound dialer and the link facts of the kernel's files, and the
// engine set of the general build (M-04c: RTR and LibreSpeed, speedset.go). An iPerf3 engine that cannot
// be made leaves the runner out.
func speedRun(read func() (*debug.BuildInfo, bool), state StateOpener, fo *ooklaFO) routerd.RunDeps {
	e, err := iperf3.New(engineDeps(read), GeneralLimits())
	if err != nil {
		return routerd.RunDeps{}
	}
	links := runner.SysLinks{Src: netx.SystemSources()}
	return routerd.RunDeps{Engine: e, EngineVersion: iperf3.EngineVersion, Dial: netx.Dialer{}.DialDirect,
		Links: links, Resolve: routedResolve(lookup(netx.SystemSources()), links.Route), // LOGFIX 7c: was unset
		General: engineSet(read, netx.SystemSources(), state, fo)}
}

// GeneralLimits are the iPerf3 engine's limits on the general build: the brief's limits for the
// PC and the Pi (iperf3.DefaultLimits: up to 16 streams and 60 s, as iperf.parallel and
// iperf.duration allow, 128 KiB writes), not the 32 MiB router's (4 streams, 15 s, 32 KiB).
// The router build does not link this package.
func GeneralLimits() iperf3.Limits { return iperf3.DefaultLimits() }

// tcpRmemMax reads net.ipv4.tcp_rmem max at the start of a download; not read: absent.
func tcpRmemMax() (int, bool) { return rmemMax(tcpRmemPath) }

// rmemMax reads the third number of a tcp_rmem file.
func rmemMax(path string) (int, bool) {
	b, err := os.ReadFile(path) // #nosec G304 -- the kernel's one file, or a test's
	if err != nil {
		return 0, false
	}
	return iperf3.ParseTCPRmem(b)
}

// Identity is the client_version the engine sends: the program's name and, when the build
// recorded one, the first 12 characters of its revision; never an invented version.
func Identity(read func() (*debug.BuildInfo, bool)) string {
	const name, revLen = "NetworkMeasureBox", 12
	info, ok := read()
	if !ok || info == nil {
		return name
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" && len(s.Value) >= revLen && validRevision(s.Value[:revLen]) {
			return name + "/" + s.Value[:revLen]
		}
	}
	return name
}

func validRevision(v string) bool {
	for _, c := range []byte(v) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Web wires the general web server (package S-02w): internal/web/server with the API areas
// and the general Web UI (U-01) in place of the router's lite page. The port opens only with
// [web] enabled = true in nmb.conf and a login that is ready (owner decision A, 2026-11-28); the
// general login (S-01h) is ready with its factory default admin/admin, which must be changed at
// the first login, and refused only when a login file is there and wrong. Otherwise Listen is
// never called. The login's clock is a real clock of its own; only its monotonic time is used.
// The lite page's /api/settings routes and actions are not served (the
// settings area of S-02d is the general server's config.get and config.set: config.go).
func (p Places) Web(clk clock.Clock) routerd.WebDeps {
	d := routerd.WebDeps{UI: gui.Load,
		Listen: func() (lite.Listener, error) { return net.ListenTCP("tcp", webAddr()) }}
	var links *netState
	if p.Links {
		links = startNet()
		d.NetMembers = links.withNetd(netdDial, clk)
	}
	gl, err := login.NewGeneral(login.GeneralConfig{
		Config:  login.Config{Clock: clk, Path: p.WebLogin, Owner: p.LoginOwner(), Random: kernrand.Read},
		OwnPath: p.OwnWebLogin(), OwnOwner: p.OwnLoginOwner()})
	if err != nil {
		return d // no login: the port stays closed (no_login)
	}
	d.Login = gl
	g := p.newGeneralWeb(gl)
	g.areas = append(g.areas, p.updateArea(clk), p.boxInfoArea(clk, links != nil), p.themeArea(clk), p.maintArea(clk), p.storageArea(clk), p.componentsArea(clk), p.driversArea(), p.scenarioArea(clk)) // packages P-02, BOXINFO, P-09s, G6, COMP, GAPS-4, GAPS6 item 4
	if links != nil {
		g.areas = append(g.areas, linksArea(links), netmodeArea(netdDial, clk), wifiArea(netdDial, clk), landevArea(netdDial, clk), adblockArea(clk), iperfArea(clk), p.iperfPublicArea(), wgArea(clk), ovpnArea(clk), p.backupArea(netdDial, clk), p.dyndnsArea(clk), p.collectorArea(clk), p.portfwdArea(netdDial, clk), floodArea(netdDial, clk), p.devlogArea(clk), p.shellArea(clk), proxyArea(clk), p.sysactArea(clk), p.botWebArea(clk), p.termsArea(clk), captureArea(clk), p.ooniArea(clk), p.crashArea(clk))
	}
	w := &loginWatch{state: p.WebLoginState, clk: clk}
	d.General, d.Outages, d.Status = g.build, g.setOutages, g.setFeed
	d.LoginState, d.LoginNotice, d.TrustRefused = w.State, w.Notice, g.trustCode
	return d
}

// webAddr is where the web page listens: WebPort on every address of the machine (the server
// itself takes only private, link-local and loopback peers).
func webAddr() *net.TCPAddr { return &net.TCPAddr{Port: WebPort} }

// WebPassword wires the client of --web-password and --web-password-clear on standard input.
func WebPassword(p Places, in *os.File) login.ClientDeps {
	st, err := in.Stat()
	return login.ClientDeps{In: in, Terminal: err != nil || st.Mode()&os.ModeCharDevice != 0,
		Path: p.WebLogin, Owner: p.LoginOwner(), Random: kernrand.Read}
}
