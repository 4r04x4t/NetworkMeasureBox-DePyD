//go:build !router

package fulld

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"strings"
	"testing"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/netx"
	"nmb/internal/routerd"
	"nmb/internal/web/login"
)

// The wiring of the full profile, value by value (verifier finding F4 of the round on 6ba80a7):
// what each mode and each part of the daemon is handed.

// REQ-RE-0234, -0235 (TestFullModesWired, brief 7; verifier finding F4): what each client mode
// hands its routerd entry: the run folder of the places, the two streams as they are, and the
// mode's own switch (--json, --outages, --speedtest-cancel) as it was given.
func TestFullModesWired(t *testing.T) {
	p := madeUp()
	var out, errOut bytes.Buffer
	for _, on := range []bool{false, true} {
		st := StatusDeps(p, on, &out, &errOut)
		res := ResultsDeps(p, on, &out, &errOut)
		sp := SpeedTestDeps(p, on, &out, &errOut)
		all(t, map[string]bool{
			"status: --json as given":                           st.JSON == on,
			"status: the places' folder":                        reflect.DeepEqual(st.Folder, p.Folder()),
			"status: stdout (with web_login, S-01h) and stderr": statusOutTo(st.Out, &out) && st.Stderr == io.Writer(&errOut),
			"status: the machine's boot source":                 st.Boot != nil && st.Clock == nil,
			"results: --outages as given":                       res.Outages == on,
			"results: the places' folder":                       reflect.DeepEqual(res.Folder, p.Folder()),
			"results: stdout and stderr":                        res.Out == io.Writer(&out) && res.Stderr == io.Writer(&errOut),
			"speedtest: --speedtest-cancel given":               sp.Cancel == on,
			"speedtest: the places' folder":                     reflect.DeepEqual(sp.Folder, p.Folder()),
			"speedtest: stdout and stderr":                      sp.Out == io.Writer(&out) && sp.Stderr == io.Writer(&errOut),
			"speedtest: the client's own poll":                  sp.Poll == 0 && sp.Clock == nil,
			"the folder is /run/nmbd of that user":              p.Folder().Root == runRoot && p.Folder().Rule.UID == 990,
		})
	}
}

// statusOutTo: the status client's output is stdout with web_login added (package S-01h D5(c))
// and, with the socket set, the tailscale line (N-15g).
func statusOutTo(w io.Writer, out *bytes.Buffer) bool {
	o, ok := w.(*webLoginOut)
	if !ok {
		return false
	}
	if ts, isTS := o.to.(*tailscaleOut); isTS {
		return ts.to == io.Writer(out)
	}
	return o.to == io.Writer(out)
}

// REQ-RM-0001, wiring (F4): the daemon's Deps carry every part: the probe, the speed foundation
// with its runner, the web page, the machine's readers and the durable place "disk", which must
// be there (F10).
func TestDepsCarryEveryPart(t *testing.T) {
	p := madeUp()
	var out, errOut bytes.Buffer
	d := Deps(p, &out, &errOut)
	set := func(vs ...any) bool {
		for _, v := range vs {
			if rv := reflect.ValueOf(v); !rv.IsValid() || rv.IsZero() {
				return false
			}
		}
		return true
	}
	if !set(d.Probe, d.Speed.Run.Engine, d.Web.Login) {
		t.Fatalf("deps %+v", d)
	}
	sig := WithSignals(d)
	all(t, map[string]bool{
		"stdout and stderr":                  d.Stdout == io.Writer(&out) && (d.Stderr == io.Writer(&errOut) || d.Stderr != nil), // stderr through nmbd's structured log (C-03c)
		"the speed store is on":              set(d.Speed.Enabled, d.Speed.Config, d.Speed.Stick, d.Speed.Listening),
		"the runner dials":                   set(d.Speed.Run.Dial, d.Speed.Run.Links),
		"the web page":                       set(d.Web.UI, d.Web.Listen),
		"the probe's targets":                len(d.Probe.Targets) == len(Targets()),
		"clock sync state and source":        set(d.ClockSynced, d.ClockSyncSource),
		"memory, build, boot":                set(d.Memory, d.Build, d.Boot),
		"the crash file's descriptor":        set(d.Redirect),
		"the pid":                            d.Pid == os.Getpid(),
		"profile full":                       d.Profile+ProfileName == "fullfull",
		"peers":                              reflect.DeepEqual(d.Peers, p.Peers()),
		"folder":                             reflect.DeepEqual(d.Folder, p.Folder()),
		"the durable place is the disk":      d.Durable == routerd.Durable{Code: "disk", Required: true},
		"no signals before WithSignals":      !set(d.Stop) && !set(d.Signals),
		"WithSignals gives stop and signals": set(sig.Stop, sig.Signals),
	})
}

// Brief 2.3 (F4): nmb.conf is read from the places' settings folder and only as the file of the
// roots' owner (root in the product): a file of anybody else is not taken.
func TestSettingsAreRootsFile(t *testing.T) {
	p := bedPlaces(t)
	p.ConfFolder = p.StateRoot
	do(t, os.WriteFile(filepath.Join(p.ConfFolder, speedconf.FileName), []byte("[iperf]\ntarget_port = 5999\n"), 0o600))
	if got := p.Speed().Config(); got.State != speedconf.StateOK || got.Iperf.TargetPort != 5999 {
		t.Fatalf("the settings of the roots' owner: state %s, port %d", got.State, got.Iperf.TargetPort)
	}
	foreign := p
	foreign.RootUID++
	if got := foreign.Speed().Config(); got.State != speedconf.StateUnreadable || got.Iperf.TargetPort == 5999 {
		t.Fatalf("the settings of another owner: state %s, port %d", got.State, got.Iperf.TargetPort)
	}
	elsewhere := p
	elsewhere.ConfFolder = filepath.Join(p.StateRoot, "none")
	if got := elsewhere.Speed().Config(); got.State != speedconf.StateMissing {
		t.Fatalf("another settings folder: state %s", got.State)
	}
}

// socketTable is a made-up /proc/self/net table: one listening TCP socket of each given uid.
func socketTable(uids ...uint32) string {
	var b strings.Builder
	b.WriteString("  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n")
	for i, uid := range uids {
		fmt.Fprintf(&b, "%4d: 00000000:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000 %5d        0 %d 1\n", i, uid, 100+i)
	}
	return b.String()
}

// F4 (socket count): the guard counts the listening sockets of the daemon's own uid, not
// root's and not everybody's.
func TestListeningCountsTheDaemonsSockets(t *testing.T) {
	p := bedPlaces(t)
	p.UID, p.RootUID = 990, 0
	dir := p.StateRoot
	do(t, os.WriteFile(filepath.Join(dir, "tcp"), []byte(socketTable(990, 0, 0, 990, 990, 1234)), 0o600))
	for _, name := range []string{"tcp6", "udp", "udp6"} {
		do(t, os.WriteFile(filepath.Join(dir, name), []byte(socketTable()), 0o600))
	}
	if n, err := p.listening(netx.Sources{ProcNet: dir})(); err != nil || n != 3 {
		t.Fatalf("listening sockets %d, %v; want the 3 of uid 990", n, err)
	}
}

// F4 (RecvCeiling, tcp_rmem): the iPerf3 engine gets the kernel's random bytes, the build's
// identity and the reader of the receive-buffer ceiling, which gives the third number of
// tcp_rmem and nothing for a file that is missing or broken.
func TestEngineDeps(t *testing.T) {
	d := engineDeps(func() (*debug.BuildInfo, bool) { return nil, false })
	if d.Random == nil || d.RecvCeiling == nil || d.Version != "NetworkMeasureBox" {
		t.Fatalf("engine deps %+v", d)
	}
	dir := bedPlaces(t).StateRoot
	file := filepath.Join(dir, "tcp_rmem")
	do(t, os.WriteFile(file, []byte("4096\t131072\t6291456\n"), 0o600))
	if n, ok := rmemMax(file); !ok || n != 6291456 {
		t.Fatalf("rmemMax = %d, %v", n, ok)
	}
	if n, ok := rmemMax(filepath.Join(dir, "none")); ok || n != 0 {
		t.Fatalf("rmemMax of a missing file = %d, %v", n, ok)
	}
	if tcpRmemPath != strings.Join([]string{"", "proc", "sys", "net", "ipv4", "tcp_rmem"}, "/") {
		t.Fatalf("tcp_rmem path %s", tcpRmemPath)
	}
}

// Brief Q3 (F4): the web page listens on TCP 8080 of every address, nothing else.
func TestWebAddr(t *testing.T) {
	if a := webAddr(); a.Port != 8080 || a.IP != nil || a.Zone != "" || WebPort != 8080 {
		t.Fatalf("web address %+v", a)
	}
}

// pipeWith is a pipe that holds text, as standard input of "printf ... | nmbd --web-password".
func pipeWith(t *testing.T, text string) *os.File {
	t.Helper()
	r, w, err := os.Pipe()
	do(t, err)
	t.Cleanup(func() { _ = r.Close() })
	_, err = w.WriteString(text)
	do(t, err)
	do(t, w.Close())
	return r
}

// S-01r wiring (F4): the web password client and the daemon's login use the login file of the
// places, with the places' owner; a pipe is no terminal and a character device is one. A
// password set through the client's Deps makes the daemon's login ready, and only at that path.
func TestWebLoginIsThePlacesFile(t *testing.T) {
	p := bedPlaces(t)
	p.WebLogin = filepath.Join(p.StateRoot, "web-login")
	// the general login is ready with its factory default (S-01h): no file is no refusal
	if l := p.Web(clock.New(nil, nil)).Login; l == nil || !l.Ready() {
		t.Fatal("the factory login is not ready without a file")
	}
	null, err := os.Open(os.DevNull)
	do(t, err)
	defer func() { _ = null.Close() }()
	closed := pipeWith(t, "")
	do(t, closed.Close())
	all(t, map[string]bool{
		"a character device is a terminal":  WebPassword(p, null).Terminal,
		"a pipe is no terminal":             !WebPassword(p, pipeWith(t, "x")).Terminal,
		"an input that cannot be asked":     WebPassword(p, closed).Terminal,
		"the client's file is the places'":  WebPassword(p, null).Path == p.WebLogin,
		"the client's owner is the places'": WebPassword(p, null).Owner == p.LoginOwner(),
		"the client's random source":        WebPassword(p, null).Random != nil,
	})
	d := WebPassword(p, pipeWith(t, "made-up-pass-phrase-17\n"))
	if reason := login.Set(d); reason != "" {
		t.Fatalf("setting the password: %s", reason)
	}
	if _, err := os.Lstat(p.WebLogin); err != nil {
		t.Fatalf("no login file at the places' path: %v", err)
	}
	if l := p.Web(clock.New(nil, nil)).Login; l == nil || !l.Ready() {
		t.Fatal("the daemon's login does not take the file the client wrote")
	}
	elsewhere := p
	elsewhere.WebLogin = filepath.Join(p.StateRoot, "other-login")
	if src := elsewhere.WebLoginState(); src != WebLoginDefault {
		t.Fatalf("a login at another path is taken: web_login %s", src)
	}
	if src := p.WebLoginState(); src != WebLoginRoot {
		t.Fatalf("the client's file is not root's login: web_login %s", src)
	}
}
