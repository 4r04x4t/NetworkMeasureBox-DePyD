//go:build router

package main

import (
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/netx"
	"nmb/internal/probe/echo"
	"nmb/internal/probe/engine"
	"nmb/internal/probe/sock"
	"nmb/internal/routerd"
	"nmb/internal/sandbox"
	"nmb/internal/speed/iperf3"
	"nmb/internal/speed/memguard"
	"nmb/internal/speed/runner"
	"nmb/internal/speedstore"
	"nmb/internal/statefile"
	"nmb/internal/statefile/kernrand"
	"nmb/internal/sysop"
	"nmb/internal/web/login"
	"nmb/internal/web/ui"
)

// The router profile (package RT-1043a, brief RT-1043 5.2): the Go build for the 32 MiB
// TL-WR1043ND v1 runs with one P and a 5 MiB soft memory limit unless the environment sets a
// valid GOMAXPROCS or GOMEMLIMIT itself. An invalid value does not drop the router limit: the
// router value is applied and a warning written (package RT-1043a2). GOGC 50 is set here too, not
// in the init script: under ujail only named variables reach the program, and one place cannot
// drift from another (package RT-1043a3, brief 8.1). Only the modules of the
// brief's 3.4 set are linked into this build; files that need net/http or TLS carry //go:build !router.

const (
	profileName        = "router"
	routerMaxProcs     = 1
	routerMemoryLimitB = 5 << 20
	routerGCPercent    = 50
	// routerOOMScoreAdj: nmbd is picked before netifd, dropbear or hostapd when memory runs out
	// (RT-1043a3 8.1, A3-R25). Raising one's own value needs no privilege.
	routerOOMScoreAdj = "500"
)

// The run folder of the router (brief RT-1043b 3.4): the init script makes the root as root and
// the daemon's folder below it for user nmb. The uid is a constant of the profile (the package's
// postinst writes it, the package's Require-User before DIAG-1); /etc/passwd is not read.
const (
	routerRunRoot     = "/tmp/nmb"
	routerRunName     = "nmbd"
	routerRunRootMode = 0o755
	routerRunMode     = 0o750
	routerUID         = 372
)

// The probe of the router (package M-01, router addendum; docs/briefs/M-01-notes.md): the
// default of [probe] targets (spec/config/keys.json, Python's four public resolvers; the router
// build reads no nmb.conf yet), every 500 ms, a datagram ICMP socket with a 32 KiB receive
// buffer, and the minute files on the USB data stick's nmb/ folder when it is mounted
// (tools/router/image-files/usr/libexec/nmb-data-worker mounts it vfat uid=372,gid=372,umask=0077:
// every folder and file there is 0700 and the umask cannot be undone by chmod).
const (
	routerProbeTargets  = "1.1.1.1,8.8.8.8,9.9.9.9,185.222.222.222"
	routerProbeInterval = 500 * time.Millisecond
	routerProbeRcvBuf   = 32 << 10
	routerProbeQueue    = 32
	routerDataPath      = "/mnt/nmb-data/nmb"
	routerDataMode      = 0o700
	// routerDataFileMax stays below the init script's fsize limit of 16 KiB per file.
	routerDataFileMax = 15 << 10
)

// The speed foundation's places (package SPD-1, brief SPD-1 D4, D7): the settings folder of
// F-04a 3.1 (RT-1043 4.2; the file is root's, edited by SSH), and the data stick's folder that
// the image's worker makes on the mounted vfat stick (uid 372, 0700): /mnt, then the mount point
// nmb-data (the vfat root: uid 372, 0700 while mounted), then nmb, each opened without following
// a link, on another device than /mnt and on vfat.
const (
	routerConfFolder  = "/etc/nmb"
	routerStickParent = "/mnt"
	routerStickPoint  = "nmb-data"
	routerStickFolder = "nmb"
	routerStickMode   = 0o700
	routerRootUID     = 0
)

// sandboxMode: the router build installs its own seccomp filter (RT-1043a3 B2, A3-R11).
const sandboxMode = sandbox.On

// applyProfile sets the router limits through the given setters; getenv decides whether the
// environment already chose a valid value (a valid explicit setting always wins).
// It also makes time.Local UTC (records are UTC; RT-1043a3 8.2, A3-R31) and writes the
// oom_score_adj through writeOOM; a failed write is reported and the start goes on.
func applyProfile(getenv func(string) string, setProcs func(int) int, setLimit func(int64) int64, setGC func(int) int, writeOOM func(string) error, warn io.Writer) {
	time.Local = time.UTC
	if err := writeOOM(routerOOMScoreAdj); err != nil {
		_, _ = fmt.Fprintf(warn, "nmbd: setting oom_score_adj %s: %v\n", routerOOMScoreAdj, err)
	}
	if v := getenv("GOMAXPROCS"); !validMaxProcs(v) {
		warnInvalid(warn, "GOMAXPROCS", v, strconv.Itoa(routerMaxProcs))
		setProcs(routerMaxProcs)
	}
	if v := getenv("GOMEMLIMIT"); !validMemLimit(v) {
		warnInvalid(warn, "GOMEMLIMIT", v, strconv.Itoa(routerMemoryLimitB)+"B")
		setLimit(routerMemoryLimitB)
	}
	if v := getenv("GOGC"); !validGOGC(v) {
		warnInvalid(warn, "GOGC", v, strconv.Itoa(routerGCPercent))
		setGC(routerGCPercent)
	}
}

// validGOGC: the values the Go runtime accepts in GOGC ("off" or a whole number).
func validGOGC(v string) bool {
	if v == "off" {
		return true
	}
	_, err := strconv.Atoi(v)
	return err == nil
}

// warnInvalid reports a set but unusable value; an unset one is the normal case and silent.
func warnInvalid(warn io.Writer, name, value, used string) {
	if value == "" {
		return
	}
	_, _ = fmt.Fprintf(warn, "nmbd: %s=%q is not valid; using the router value %s\n", name, value, used)
}

func validMaxProcs(v string) bool {
	n, err := strconv.Atoi(v)
	return err == nil && n > 0
}

func validMemLimit(v string) bool {
	if v == "off" {
		return true
	}
	// the unit suffixes the Go runtime accepts in GOMEMLIMIT (longest first)
	for _, s := range []string{"KiB", "MiB", "GiB", "TiB", "B"} {
		if strings.HasSuffix(v, s) {
			v = strings.TrimSuffix(v, s)
			break
		}
	}
	n, err := strconv.ParseInt(v, 10, 64)
	return err == nil && n >= 0
}

// startDaemon is --daemon of the router build. sandbox.Require is called before anything is
// opened, read or written (brief RT-1043b 3.1 point 2, verifier finding M4): any state but
// Installed is one line on stderr and exit code 1. The daemon body is reached with the proof
// Require gives and in no other way: routerd.Run takes a sandbox.Proof and refuses the zero
// value, and only Require can make another one, from what sandbox.Install itself returned.
// So no flag, variable, file or new package can lead around the filter (second check of
// RT-1043b1, finding 1): there is nothing such a path could hand to Run.
func startDaemon(state sandbox.Outcome, stdout, stderr io.Writer) int {
	proof, err := sandbox.Require(state)
	if err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return routerd.Run(proof, routerDeps(stdout, stderr))
}

// startStatus is --status of the router build (brief RT-1043b 3.5, B-R25): the same three
// statements as startDaemon. Without the filter it is the same one line and exit code 1, and
// the client, which opens the run folder and the socket, is reached with the proof only.
func startStatus(state sandbox.Outcome, asJSON bool, stdout, stderr io.Writer) int {
	proof, err := sandbox.Require(state)
	if err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return routerd.Status(proof, statusDeps(asJSON, stdout, stderr))
}

// routerDeps wires the daemon body to the machine. The clock is made inside the body from the
// boot source (the boot id file is read behind the proof, not here).
func routerDeps(stdout, stderr io.Writer) routerd.Deps {
	stop, other, _ := routerd.Signals()
	return routerd.Deps{
		Boot:            routerd.NewBootSource(),
		Folder:          routerFolder(),
		Stdout:          stdout,
		Stderr:          stderr,
		Stop:            stop,
		Signals:         other,
		Pid:             os.Getpid(),
		ClockSynced:     routerd.ClockSynced,
		ClockSyncSource: routerd.ClockSyncSource,
		Profile:         profileName,
		Peers:           routerPeers(),
		Build:           debug.ReadBuildInfo,
		Memory:          routerd.ReadMemory,
		Redirect:        routerd.RedirectStderr,
		Probe:           routerProbe(),
		Speed:           routerSpeed(),
		Web:             routerWeb(clock.New(nil, nil)),
	}
}

// routerWebPort is the port of the web page (packages RT-WEB-1, RT-WEB-2): TCP 8080 on every
// address of the unit. nmbd holds no capability, so it cannot take a port below 1024; the
// package's fw4 include (tools/router/files/etc/nmbd/fw4-ports.nft) lets 8080 in from the LAN
// bridge and from private sources on the other sides (owner decision B), and the server itself
// takes only private, link-local and loopback peers.
const routerWebPort = 8080

// routerWebLogin is the web page's password hash (package S-01r, brief D3): root's, group nmb,
// mode 0640, so nmbd (user nmb in ujail, which has no mount namespace and sees /etc as it is)
// reads it and cannot change it. /etc is kept by sysupgrade.
const (
	routerWebLogin = "/etc/nmb/web-login"
	routerNMBGID   = 372
)

// routerLoginOwner is who must own the login file.
func routerLoginOwner() login.Owner { return login.Owner{UID: routerRootUID, GID: routerNMBGID} }

// routerWeb wires the web server; the embedded UI is loaded only when the port opens (a web
// that is off costs no heap), and a broken UI leaves the web member at internal.
// Owner decision A (2026-11-28): the port opens only with [web] enabled = true in nmb.conf and a
// login that is Ready (the owner set a password with nmbd --web-password); otherwise the port
// stays closed and Listen is never called. The login's clock is a real clock of its own (the
// daemon's is made inside the body); its lockouts and expiries use only its monotonic time.
func routerWeb(clk clock.Clock) routerd.WebDeps {
	d := routerd.WebDeps{UI: ui.Load,
		Listen: func() (net.Listener, error) { return net.ListenTCP("tcp", &net.TCPAddr{Port: routerWebPort}) }}
	if l, err := login.New(login.Config{Clock: clk, Path: routerWebLogin, Owner: routerLoginOwner(), Random: kernrand.Read}); err == nil {
		d.Login = l
	}
	d.Settings = routerWebSettings()
	// the firmware update and factory reset go through the root helper (package RTUI2)
	d.System = sysop.Client{Dir: sysop.DefaultDir}
	return d
}

// routerWebSettings is where the web page's own speed settings live (package RT-WEB-2, brief D2):
// the file web-settings.conf in the data stick's folder, reached through the mount-checked
// handle only (never on flash: without the stick nothing can be saved, and root's values hold).
// nmbd writes nothing below /etc. The values' ranges are narrowed by this build's engine limits,
// and a server is an IP literal: the router wires no name resolver (routerRun).
//
//go:noinline
func routerWebSettings() routerd.WebSettings {
	lim := iperf3.RouterLimits()
	return routerd.WebSettings{Stick: routerMount().Open,
		Rule:   statefile.FileRule{UID: routerUID, GID: routerUID, Mode: routerStickMode},
		Limits: speedconf.WebLimits{MaxDuration: int64(lim.MaxDuration / time.Second), MaxStreams: int64(lim.MaxStreams), Engines: true}}
}

// startWebPassword is --web-password and --web-password-clear of the router build (package
// S-01r): the same three statements as startStatus, then the client of internal/web/login on
// standard input. It prints "web-login: set" (or "cleared") or a refusal code, never a byte of
// the password.
func startWebPassword(state sandbox.Outcome, clear bool, stdout, stderr io.Writer) int {
	_, err := sandbox.Require(state)
	if err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return setWebPassword(clear, stdout, stderr)
}

// setWebPassword is the client of internal/web/login on standard input, reached behind the
// filter only (startWebPassword).
func setWebPassword(clear bool, stdout, stderr io.Writer) int {
	st, err := os.Stdin.Stat()
	d := login.ClientDeps{In: os.Stdin, Terminal: err != nil || st.Mode()&os.ModeCharDevice != 0,
		Path: routerWebLogin, Owner: routerLoginOwner(), Random: kernrand.Read}
	reason, done := "", "set"
	if clear {
		reason, done = login.Clear(d), "cleared"
	} else {
		reason = login.Set(d)
	}
	if reason != "" {
		_, _ = fmt.Fprintf(stderr, "web-login: refused: %s\n", reason)
		return exitFailure
	}
	return write(stdout, stderr, "web-login: "+done+"\n")
}

// routerProbe is the probe's configuration; nil when the target list does not parse (a build
// error, caught by TestRouterProbeDefaults).
func routerProbe() *routerd.ProbeConfig {
	var targets []netip.Addr
	for _, f := range strings.Split(routerProbeTargets, ",") {
		a, err := netip.ParseAddr(f)
		if err != nil {
			return nil
		}
		targets = append(targets, a)
	}
	return &routerd.ProbeConfig{
		Targets:  targets,
		Interval: routerProbeInterval,
		Open:     openEcho,
		Random:   kernrand.Read,
		Data: routerd.DataPlace{
			Path: routerDataPath,
			Rule: statefile.DirRule{UID: routerUID, GID: statefile.AnyGroup, Mode: routerDataMode, Persistent: true},
			File: statefile.FileRule{UID: routerUID, GID: statefile.AnyGroup, Mode: routerDataMode, MaxBytes: routerDataFileMax},
		},
		// the outage engine's state and list (package M-02a): on the mount-checked stick folder
		// of SPD-1 only, never in flash
		Outage: routerd.OutageConfig{Stick: routerMount().Open,
			StickRule: statefile.FileRule{UID: routerUID, GID: routerUID, Mode: routerStickMode}},
	}
}

// openEcho opens the router's echo socket.
func openEcho(f echo.Family, c clock.Clock) (engine.Conn, error) {
	return sock.Open(f, routerProbeRcvBuf, routerProbeQueue, c)
}

// routerSpeed wires the settings reader and the result store (package SPD-1). Every file on the
// stick gets the mode the vfat mount gives (umask 0077: 0700); the kernel refuses another one.
//
// The settings are root's nmb.conf with the web page's override read over it (package RT-WEB-2,
// brief D4): only while root's file says [web] enabled = true and does not close the actions,
// and only from the mounted stick. Every reader (the schedule at each evaluation, each job, each
// action) looks at both files afresh, so a saved value and root's switch hold without a restart;
// the one Reader parses a file again only when its bytes changed (fix round 2, finding 3: a
// parse of root's file at every request of the page cost more memory than the board has to give).
func routerSpeed() routerd.SpeedDeps {
	m := routerMount()
	conf := speedconf.NewReader(speedconf.Source{Folder: routerConfFolder, Owner: routerRootUID}, routerWebSettings().Overlay())
	return routerd.SpeedDeps{
		Enabled:   true,
		Config:    conf.Read,
		Stick:     m.Open,
		StickRule: statefile.FileRule{UID: routerUID, GID: routerUID, Mode: routerStickMode},
		Listening: func() (int, error) { return netx.ListeningSockets(netx.SystemSources(), routerUID) },
		Run:       routerRun(debug.ReadBuildInfo),
	}
}

// routerRun wires the speed-test runner (package M-04a, brief M-04a R1, D5, D19): M-09a's iPerf3
// engine with the router's limits, its cookie and payload seed from the kernel (no crypto/rand),
// the unbound dialer of NET-min and the link facts of the kernel's files. An engine that cannot
// be made leaves the runner out.
func routerRun(read func() (*debug.BuildInfo, bool)) routerd.RunDeps {
	e, err := guarded(iperf3.New(iperf3.Deps{Random: kernrand.Read, Version: identity(read), RecvCeiling: tcpRmemMax}, iperf3.RouterLimits()))
	if err != nil {
		return routerd.RunDeps{}
	}
	return routerd.RunDeps{Engine: e, EngineVersion: iperf3.EngineVersion, Dial: netx.Dialer{}.DialDirect,
		Links: runner.SysLinks{Src: netx.SystemSources()}, Resolve: resolveDirect, General: runner.GeneralOptions{HTTP: libreSpeed(identity(read)), More: brokeredEngines()}}
}

// tcpRmemPath holds the kernel's receive-buffer autotuning limits (the ceiling the package's
// /etc/sysctl.d/90-nmb-rmem.conf raises).
const tcpRmemPath = "/proc/sys/net/ipv4/tcp_rmem"

// tcpRmemMax reads net.ipv4.tcp_rmem max at the start of a download (FIX-rcvbuf): the ceiling
// the window_limited flag of an autotuned download is computed against; not read: absent.
func tcpRmemMax() (int, bool) {
	b, err := os.ReadFile(tcpRmemPath)
	if err != nil {
		return 0, false
	}
	return iperf3.ParseTCPRmem(b)
}

// identity is the client_version the engine sends: the program's name and, when the build
// recorded one, the first 12 characters of its revision; never an invented version.
func identity(read func() (*debug.BuildInfo, bool)) string {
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

// routerMount is the data stick's folder: /mnt (root's), nmb-data and nmb (uid 372, 0700), on vfat,
// or on the image's RAM store (a tmpfs the image's nmb-ramdata mounts there when no stick is
// plugged; package RTIMG).
// It is used at several places and kept out of line (the build's size).
//
//go:noinline
func routerMount() speedstore.Mount {
	stick := statefile.DirRule{UID: routerUID, GID: routerUID, Mode: routerStickMode, Persistent: true}
	return speedstore.Mount{Parent: routerStickParent, ParentRule: statefile.DirRule{UID: routerRootUID, GID: statefile.AnyGroup},
		Point: routerStickPoint, PointRule: stick, Folder: routerStickFolder, Rule: stick, FSType: speedstore.MsdosSuperMagic, AltFSType: speedstore.TmpfsMagic}
}

// startResults is --results and --outages of the router build (packages SPD-1, M-02a): the same three statements as
// startStatus, the client reached with the proof only.
func startResults(state sandbox.Outcome, outages bool, stdout, stderr io.Writer) int {
	proof, err := sandbox.Require(state)
	if err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return routerd.Results(proof, routerd.ResultsDeps{Folder: routerFolder(), Out: stdout, Stderr: stderr, Outages: outages})
}

// startSpeedTest is --speedtest and --speedtest-cancel of the router build (package M-04a): the
// same three statements as startStatus, the client reached with the proof only.
func startSpeedTest(state sandbox.Outcome, cancel bool, stdout, stderr io.Writer) int {
	proof, err := sandbox.Require(state)
	if err != nil {
		return routerd.RefuseStart(clock.New(nil, nil), stderr, err)
	}
	return routerd.SpeedTest(proof, routerd.SpeedDepsCLI{Folder: routerFolder(), Out: stdout, Stderr: stderr, Cancel: cancel})
}

// startSpeedDirect: --speedtest-direct is the full build's foreground speed test (package M-17,
// whose engines need net/http and TLS, which the router build does not link). A usage error here.
func startSpeedDirect(_ sandbox.Outcome, _, stderr io.Writer) int {
	return usageError(stderr, fmt.Errorf("--speedtest-direct is not available in this build"))
}

// statusDeps wires the status client to the machine: the same folder and boot source as the
// daemon's, so that the record's boot stamp and the reader's compare.
func statusDeps(asJSON bool, stdout, stderr io.Writer) routerd.StatusDeps {
	return routerd.StatusDeps{Boot: routerd.NewBootSource(), Folder: routerFolder(), Out: stdout, Stderr: stderr, JSON: asJSON,
		Avail: memguard.ProcAvailable, MinAvail: memguard.RouterLimits().Floor}
}

// routerBotUID is user nmbbot, the Telegram bot's own user (package RT-BOT-1, brief D3, D4): a
// separate program, cmd/nmb-bot, of which nmbd links nothing.
const routerBotUID = 373

// routerPeers is the uid table of the control socket (brief RT-1043b 3.5): the daemon's own
// user, root, and the bot's user (RT-BOT-1 D4: it hosts the component bot, which no verb names
// as a caller, so it is answered on status.get alone); every other uid hosts nothing and is
// refused.
func routerPeers() routerd.PeerTable {
	return routerd.PeerTable{routerUID: routerd.Component, 0: routerd.RootComponent, routerBotUID: routerd.BotComponent}
}

// routerFolder is the run folder as the init script makes it: the root root-owned 0755, the
// daemon's folder nmb:nmb 0750 (brief RT-1043b 3.4; F-04c 3.9.1).
func routerFolder() routerd.Folder {
	return routerd.Folder{
		Root:     routerRunRoot,
		RootRule: statefile.DirRule{UID: 0, GID: statefile.AnyGroup, Mode: routerRunRootMode},
		Name:     routerRunName,
		Rule:     statefile.DirRule{UID: routerUID, GID: routerUID, Mode: routerRunMode},
	}
}

// rtrBuild: the router build has no RTR engine (package M-08); --rtr-accept and --rtr-withdraw
// are not defined in it and nothing of them is linked.
const rtrBuild = false

// withRTR leaves the system as it is: see rtrBuild.
func withRTR(s system) system { return s }

// ooklaCommand: the router build has no Ookla engine (package M-10, D-01); --ookla-* are
// unknown options there and nothing of them is linked.
func ooklaCommand(sandbox.Outcome, []string, io.Writer, io.Writer) (int, bool) { return 0, false }

// configEntry: the router build has no settings commands (package SETTINGS-ALL); --config-list,
// --config-get and --config-set are unknown options there, and nothing of them is linked.
func configEntry(sandbox.Outcome, []string, io.Writer, io.Writer) (int, bool) { return 0, false }
