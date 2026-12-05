//go:build !router

package svc

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"nmb/internal/clock"
	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
	"nmb/internal/ooklasvc"
	"nmb/internal/ovpn"
	"nmb/platform/linux/rtnl"
)

// Fixed system places.
const (
	StateDir    = "/var/lib/nmb-ovpn"
	runDir      = "/run/nmb-ovpn"
	passwdPath  = "/etc/passwd"
	peerUser    = "nmbd"
	serviceUser = "nmb-ovpn"
	stopGrace   = 5 * time.Second
)

// binCandidates are the places distributions install openvpn; PATH is not searched.
var binCandidates = []string{"/usr/sbin/openvpn", "/usr/bin/openvpn"}

// FindBin is the first installed openvpn program ("" when none).
func FindBin() string {
	for _, p := range binCandidates {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// ServeSystem is nmb-ovpn --serve until SIGTERM or SIGINT.
func ServeSystem(stderr io.Writer) int {
	logf := func(code string) { _, _ = fmt.Fprintf(stderr, "nmb-ovpn: %s\n", code) }
	lg, lerr := svclog.Open(obslog.CompVpn(), svclog.Options{Out: stderr,
		Journal: svclog.OnJournal(os.Stderr), RunDir: runDir})
	if lerr == nil {
		defer lg.Close()
		logf = func(code string) { lg.Logf("%s", code) }
	}
	b, _ := readFile(passwdPath, 1<<20)
	uid, ok := ooklasvc.LookupUID(b, peerUser)
	if !ok {
		logf("refused: no_user " + peerUser)
		return 1
	}
	ln, err := Listen(SocketPath)
	if err != nil {
		logf("refused: listen " + err.Error())
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	clk := clock.New(nil, nil)
	s := &Service{Clock: clk, Store: Store{Dir: StateDir}, Bin: FindBin(), MgmtPath: MgmtSocket,
		User: serviceUser, Mgmt: ovpn.Mgmt{Path: MgmtSocket, Clock: clk}, Netd: NetdSocketClient{Path: NetdSocket},
		Rand: rand.Reader, Logf: logf, Forwarder: ForwarderFile(LANFile)}
	s.Runner = execRunner{bin: s.Bin, out: stderr, clk: clk}
	if rt, err := rtnl.Open(); err == nil {
		defer func() { _ = rt.Close() }()
		s.Kernel = rtKernel{rt}
	}
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	err = (&Server{Listener: ln, PeerUIDs: []uint32{0, uid}, Svc: s}).Serve(ctx)
	stop()
	<-done
	if err != nil {
		logf("serve " + err.Error())
		return 1
	}
	return 0
}

// execRunner runs openvpn as a child: an argument list, no shell, an empty environment.
type execRunner struct {
	bin string
	out io.Writer
	clk clock.Clock
}

func (r execRunner) Start(conf string) (Proc, error) {
	cmd := exec.Command(r.bin, "--config", conf) // #nosec G204 -- a fixed program path and the own config file
	cmd.Env = []string{}
	cmd.Dir = "/"
	cmd.Stdout, cmd.Stderr = r.out, r.out
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &child{cmd: cmd, done: make(chan struct{}), clk: r.clk}
	go func() { _ = cmd.Wait(); close(p.done) }()
	return p, nil
}

type child struct {
	cmd  *exec.Cmd
	done chan struct{}
	clk  clock.Clock
}

func (c *child) Done() <-chan struct{} { return c.done }

// Stop sends SIGTERM and, after a grace time, SIGKILL.
func (c *child) Stop() {
	_ = c.cmd.Process.Signal(syscall.SIGTERM)
	grace := c.clk.NewTimer(stopGrace)
	defer grace.Stop()
	select {
	case <-c.done:
	case <-grace.C():
		_ = c.cmd.Process.Kill()
	}
}

// rtKernel is Kernel over rtnetlink.
type rtKernel struct{ rt *rtnl.Backend }

func (k rtKernel) LinkExists(ctx context.Context, name string) (bool, error) {
	_, err := k.rt.LinkByName(ctx, name)
	if err == nil {
		return true, nil
	}
	if rtnl.IsNotFound(err) {
		return false, nil
	}
	return false, err
}

func (k rtKernel) Adopt(ctx context.Context, name, alias string) error {
	return k.rt.LinkSetAlias(ctx, name, ovpn.LinkKinds, alias)
}
