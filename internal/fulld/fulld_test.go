//go:build !router

package fulld

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	ovpnsvc "nmb/internal/ovpn/svc"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"nmb/internal/routerd"
	"nmb/internal/statefile"
	"nmb/internal/testbed/host"
	"nmb/internal/web/login"
)

// madeUp are places with a made-up daemon user (uid 990, gid 991) and root as the roots' owner,
// on the product's paths: what System gives the daemon started by the unit.
func madeUp() Places {
	p := Places{RunRoot: runRoot, StateRoot: stateRoot, ConfFolder: confFolder, WebLogin: webLogin, RootUID: rootUID,
		TailscaleSocket: "/run/tailscale/tailscaled.sock"}
	p.UID, p.GID, p.Known = 990, 991, true
	return p
}

// madeUpSystem is madeUp as System gives it: with the link watcher on (tests of other parts keep
// it off, so they never read the machine's links).
func madeUpSystem() Places {
	p := madeUp()
	p.Links, p.ServiceSockets = true, true
	return p
}

// REQ-AR-0048 (TestFullFolderRule, brief 2.3, 7): the run folder is "nmbd" below the root-owned
// run root, owned by the daemon's user with mode 0750; the state folder is "nmbd" below the
// root-owned state root, the daemon's alone (0700) and persistent; every file there is 0600.
// The paths are the brief's.
func TestFolderRule(t *testing.T) {
	p := madeUp()
	want := routerd.Folder{Root: strings.Join([]string{"", "run"}, "/"), RootRule: statefile.DirRule{UID: 0, GID: statefile.AnyGroup},
		Name: "nmbd", Rule: statefile.DirRule{UID: 990, GID: statefile.AnyGroup, Mode: 0o750}}
	if got := p.Folder(); !reflect.DeepEqual(got, want) {
		t.Fatalf("run folder %+v, want %+v", got, want)
	}
	if got, want := p.stateRule(), (statefile.DirRule{UID: 990, GID: statefile.AnyGroup, Mode: 0o700, Persistent: true}); got != want {
		t.Fatalf("state folder %+v, want %+v", got, want)
	}
	if got, want := p.fileRule(), (statefile.FileRule{UID: 990, GID: statefile.AnyGroup, Mode: 0o600}); got != want {
		t.Fatalf("state files %+v, want %+v", got, want)
	}
	if stateRoot != strings.Join([]string{"", "var", "lib"}, "/") || confFolder != strings.Join([]string{"", "etc", "nmb"}, "/") ||
		webLogin != confFolder+"/web-login" || folderName != "nmbd" {
		t.Fatalf("places %s %s %s %s", stateRoot, confFolder, webLogin, folderName)
	}
}

// Brief 2.3, 8: the peers of the control socket are the daemon's own user and root, and nobody
// else: a user that is not known is no peer, root is never the daemon's component, and the row
// is the uid's, not the gid's. The login file is root's and the daemon's group reads it.
func TestPeersAndLoginOwner(t *testing.T) {
	p := madeUp()
	if got, want := p.Peers(), (routerd.PeerTable{0: routerd.RootComponent, 990: routerd.Component}); !reflect.DeepEqual(got, want) {
		t.Fatalf("peers %v, want %v", got, want)
	}
	onlyRoot := routerd.PeerTable{0: routerd.RootComponent}
	unknown := madeUp()
	unknown.Known = false // the ids are still set: a guard that asked only for the uid would add the row
	asRoot := madeUp()
	asRoot.UID, asRoot.GID = 0, 0
	for name, q := range map[string]Places{"unknown user": unknown, "the daemon's user is root": asRoot} {
		if got := q.Peers(); !reflect.DeepEqual(got, onlyRoot) {
			t.Errorf("%s: peers %v, want %v", name, got, onlyRoot)
		}
	}
	if got, want := p.LoginOwner(), (login.Owner{UID: 0, GID: 991}); got != want {
		t.Fatalf("login owner %+v, want %+v", got, want)
	}
}

// Fail closed (brief 6, run-time detection): when the daemon's user is not known, the run
// folder's rule is one the unit's folder (the user's, 0750) never meets, the state folder is
// not opened, and only root is a peer.
func TestUnknownUserOpensNothing(t *testing.T) {
	p := madeUp()
	p.Known = false // the ids are still set: nothing may be opened for them
	f := p.Folder()
	if f.Rule.UID != rootUID || f.Rule.Mode != 0o700 {
		t.Fatalf("run folder rule %+v", f.Rule)
	}
	if dir, err := p.openState(); err == nil || statefile.ReasonOf(err) != statefile.ReasonWrongOwner {
		t.Fatalf("openState: %v, %v", dir, err)
	}
	if got := p.Peers(); !reflect.DeepEqual(got, routerd.PeerTable{0: routerd.RootComponent}) {
		t.Fatalf("peers %v", got)
	}
}

// bedPlaces are places on folders of the test bed, the test's user in the place of root and nmbd.
func bedPlaces(t *testing.T) Places {
	t.Helper()
	state, err := host.Layout(t).Dir(host.RootState)
	if err != nil {
		t.Fatal(err)
	}
	uid, gid := uint32(os.Getuid()), uint32(os.Getgid()) // #nosec G115 -- never negative on Linux
	return Places{StateRoot: state, RootUID: uid, UID: uid, GID: gid, Known: true}
}

// all fails the test for every named condition that does not hold.
func all(t *testing.T, conds map[string]bool) {
	t.Helper()
	for name, ok := range conds {
		if !ok {
			t.Errorf("not true: %s", name)
		}
	}
}

// do fails the test when a step of its set-up fails.
func do(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Brief 2.3, 8: the state folder is opened through its root without following a link, and only
// when it is the daemon's own with mode 0700; a folder of another mode, a link in its place, a
// missing folder and a root that is not the roots' owner's are refused.
func TestStateFolderIsCheckedAndNoLinkFollowed(t *testing.T) {
	p := bedPlaces(t)
	path := filepath.Join(p.StateRoot, folderName)
	_, err := p.openState()
	all(t, map[string]bool{"a missing folder is refused as missing": statefile.ReasonOf(err) == statefile.ReasonMissing})

	other := filepath.Join(p.StateRoot, "elsewhere")
	do(t, os.Mkdir(other, 0o700))
	do(t, os.Symlink(other, path))
	_, err = p.openState()
	all(t, map[string]bool{"a link in the folder's place is not followed": err != nil})

	do(t, os.Remove(path))
	do(t, os.Mkdir(path, 0o700))
	do(t, os.Chmod(path, 0o750)) // #nosec G302 -- the wrong mode is the test
	_, err = p.openState()
	all(t, map[string]bool{"mode 0750 is refused": statefile.ReasonOf(err) == statefile.ReasonBadFolder})

	do(t, os.Chmod(path, 0o700)) // #nosec G302 -- a folder: the mode the state folder must have
	dir, err := p.openState()
	do(t, err)
	_ = dir.Close()

	foreign := p
	foreign.RootUID++ // the root is the test user's, not this "root"'s
	_, err = foreign.openState()
	all(t, map[string]bool{"a root of another owner is refused": statefile.ReasonOf(err) == statefile.ReasonWrongOwner})
	wrongUser := p
	wrongUser.UID++
	_, err = wrongUser.openState()
	all(t, map[string]bool{"a folder of another user is refused": statefile.ReasonOf(err) == statefile.ReasonWrongOwner})
}

// Brief 6 (probe targets): the probe pings the default of [probe] targets of
// spec/config/keys.json every 500 ms, never a loopback target, writes its minute files and the
// outage engine's files to the state folder with mode 0600, and takes its randomness and its
// socket from the product's packages.
func TestProbeDefaults(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "spec", "config", "keys.json"))
	if err != nil {
		t.Fatal(err)
	}
	var keys struct {
		Keys map[string]struct {
			Default string `json:"default"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatal(err)
	}
	if def := keys.Keys["probe.targets"].Default; def == "" || def != probeTargets {
		t.Fatalf("probe targets %q, the default of spec/config/keys.json is %q", probeTargets, def)
	}
	p := madeUp()
	p.ConfFolder = t.TempDir()
	cfg := p.Probe()
	if cfg == nil {
		t.Fatal("no probe")
	}
	for _, a := range cfg.Targets {
		if a.IsLoopback() || !a.IsValid() {
			t.Errorf("target %s", a)
		}
	}
	wantFile := statefile.FileRule{UID: 990, GID: statefile.AnyGroup, Mode: 0o600, MaxBytes: dataFileMax}
	all(t, map[string]bool{
		"four targets":                         len(cfg.Targets) == 4,
		"every 500 ms":                         cfg.Interval == 500*time.Millisecond,
		"no loopback target allowed":           !cfg.AllowLoopback,
		"the socket and the random source":     cfg.Open != nil && cfg.Random != nil,
		"minute files in the state folder":     cfg.Data.Path == stateRoot+"/"+folderName && cfg.Data.Rule == p.stateRule(),
		"minute files 0600, at most 64 KiB":    cfg.Data.File == wantFile && dataFileMax == 64<<10,
		"outage files in the state folder":     cfg.Outage.Stick != nil && cfg.Outage.StickRule == p.fileRule(),
		"the outage threshold is the engine's": cfg.Outage.Threshold == 0 && cfg.Outage.Roles == nil,
	})
}

// The target list is taken whole or not at all, and the echo socket is asked for with the
// router's receive buffer and queue (32 KiB, 32 packets).
func TestTargetListAndSocketSizes(t *testing.T) {
	if got := parseTargets("192.0.2.1,198.51.100.7"); len(got) != 2 || got[1].String() != "198.51.100.7" {
		t.Fatalf("parseTargets = %v", got)
	}
	for _, bad := range []string{"192.0.2.1,nonsense,198.51.100.7", "192.0.2.1,", "", "192.0.2.1 198.51.100.7"} {
		if got := parseTargets(bad); got != nil {
			t.Errorf("parseTargets(%q) = %v, want nothing", bad, got)
		}
	}
	if probeRcvBuf != 32<<10 || probeQueue != 32 {
		t.Fatalf("echo socket sizes %d, %d", probeRcvBuf, probeQueue)
	}
}

// Brief 3, Q5: the speed foundation is on, reads nmb.conf of the settings folder as root's
// file, stores its rows in the state folder, counts the daemon's own listening sockets and has
// the iPerf3 engine with the direct dialer; the web page has its UI, its port and a login that
// is not ready without its file; the daemon's other parts are the machine's readers.
func TestSpeedAndWebAreWired(t *testing.T) {
	// the product's users on folders of the test (verify B3): nothing of the host's /etc/nmb or
	// /var/lib/nmbd (an installed nmbd's login file) is read
	p := madeUp()
	dir := t.TempDir()
	p.RunRoot, p.StateRoot, p.ConfFolder = filepath.Join(dir, "run"), filepath.Join(dir, "lib"), filepath.Join(dir, "etc")
	p.WebLogin = filepath.Join(p.ConfFolder, "web-login")
	s := p.Speed()
	if s.Run.Engine == nil {
		t.Fatal("no speed engine")
	}
	all(t, map[string]bool{
		"the store is on":               s.Enabled,
		"settings, store and guard":     s.Config != nil && s.Stick != nil && s.Listening != nil,
		"rows 0600":                     s.StickRule == p.fileRule(),
		"the engine is iPerf3":          s.Run.Engine.Code() == "iperf3" && s.Run.EngineVersion != "",
		"dialer and link facts":         s.Run.Dial != nil && s.Run.Links != nil,
		"the schedule's own first wait": s.Run.FirstDelay == 0,
	})
	d := Deps(p, os.Stdout, os.Stderr)
	if d.Web.Login == nil {
		t.Fatal("no login")
	}
	all(t, map[string]bool{
		"the web page's UI and port":        d.Web.UI != nil && d.Web.Listen != nil && WebPort == 8080,
		"the factory login without a file":  d.Web.Login.Ready() && d.Web.General != nil,
		"no lite settings on the general":   d.Web.Settings.Stick == nil,
		"profile full":                      d.Profile == "full",
		"probe, boot, memory, build":        d.Probe != nil && d.Boot != nil && d.Memory != nil && d.Build != nil,
		"the crash file's descriptor":       d.Redirect != nil,
		"the process's pid":                 d.Pid == os.Getpid(),
		"no signals and no clock of Deps":   d.Stop == nil && d.Clock == nil,
		"the peers are the places' peers":   reflect.DeepEqual(d.Peers, p.Peers()),
		"the folder is the places' folder":  reflect.DeepEqual(d.Folder, p.Folder()),
		"WithSignals gives the stop signal": WithSignals(routerd.Deps{}).Stop != nil,
	})
}

// The engine's client_version carries the build's revision when there is one, and never an
// invented version.
func TestIdentity(t *testing.T) {
	for _, c := range []struct {
		info *debug.BuildInfo
		ok   bool
		want string
	}{
		{nil, false, "NetworkMeasureBox"},
		{&debug.BuildInfo{}, true, "NetworkMeasureBox"},
		{&debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "0123456789abcdef0123"}}}, true, "NetworkMeasureBox/0123456789ab"},
		{&debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "0123456789AB;rm"}}}, true, "NetworkMeasureBox"},
		{&debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "0123"}}}, true, "NetworkMeasureBox"},
		{&debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "0123456789a"}}}, true, "NetworkMeasureBox"},
		{&debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "0123456789ag0000"}}}, true, "NetworkMeasureBox"},
		{&debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "fedcba987654"}}}, true, "NetworkMeasureBox/fedcba987654"},
		{&debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.time", Value: "0123456789abcdef"}}}, true, "NetworkMeasureBox"},
	} {
		if got := Identity(func() (*debug.BuildInfo, bool) { return c.info, c.ok }); got != c.want {
			t.Errorf("identity %q, want %q", got, c.want)
		}
	}
}

// valueNames are the names of package routerd this package may use: types, constants and the
// readers of the machine that go into Deps. Every way into the daemon body or a client (Run,
// Status, Results, SpeedTest, RefuseStart and the nmbprobe build's *Unfiltered) is missing;
// SpeedDepsCLI is the value the speed test client is given, not the client.
var valueNames = []string{"BotComponent", "ClockSyncSource", "ClockSynced", "Component", "DataPlace", "Deps", "Durable", "Folder",
	// GeneralParts, GeneralServer, OutageReader and StatusFeed: the general web server's hand-offs
	// (package S-02w), values the body gives the builder
	"GeneralParts", "GeneralServer", "HistorySink", "NewBootSource", "OutageConfig", "OutageReader", "PeerTable", "ProbeConfig", "ReadMemory",
	"RedirectStderr", "ResultsDeps", "RootComponent", "RunDeps", "Signals", "SpeedDeps", "SpeedDepsCLI", "StatusDeps",
	"StatusFeed", "VerbBotSettings", "VerbDiag", "VerbLLM", "VerbReport", "VerbReportPart", "WebDeps", "WebSettings"}

// Brief B1, 8 (no way around the filter): the product files of this package name only values
// of package routerd, never an entry of the daemon or a client, and do not import package
// sandbox, reflect or unsafe; they have no init, no package-level variable and no linkname.
func TestOnlyValuesOfRouterd(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), e.Name(), nil, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		checkProductFile(t, e.Name(), f, seen)
	}
	var got []string
	for n := range seen {
		got = append(got, n)
	}
	sort.Strings(got)
	if !reflect.DeepEqual(got, valueNames) {
		t.Fatalf("names of package routerd in internal/fulld:\n  %v\nreviewed:\n  %v", got, valueNames)
	}
}

// checkProductFile notes the file's names of package routerd and fails on a refused import or
// declaration.
func checkProductFile(t *testing.T, name string, f *ast.File, seen map[string]bool) {
	t.Helper()
	for _, im := range f.Imports {
		path, _ := strconv.Unquote(im.Path.Value)
		if path == "nmb/internal/sandbox" || path == "reflect" || path == "unsafe" || im.Name != nil {
			t.Errorf("%s imports %s", name, path)
		}
	}
	for _, d := range f.Decls {
		if refusedDecl(d) {
			t.Errorf("%s has a func init or a package-level variable", name)
		}
	}
	for _, g := range f.Comments {
		for _, c := range g.List {
			if strings.Contains(c.Text, "go:linkname") {
				t.Errorf("%s has the directive %s", name, c.Text)
			}
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if x, ok := sel.X.(*ast.Ident); ok && x.Name == "routerd" {
				seen[sel.Sel.Name] = true
			}
		}
		return true
	})
}

// refusedDecl: a func init or a package-level variable.
func refusedDecl(d ast.Decl) bool {
	if fn, ok := d.(*ast.FuncDecl); ok {
		return fn.Recv == nil && fn.Name.Name == "init"
	}
	g, ok := d.(*ast.GenDecl)
	return ok && g.Tok == token.VAR
}

// N-14c: nmbd dials nmb-ovpn's own socket.
func TestOVPNSocketIsTheService(t *testing.T) {
	if ovpnSocket != ovpnsvc.SocketPath {
		t.Fatal(ovpnSocket)
	}
}
