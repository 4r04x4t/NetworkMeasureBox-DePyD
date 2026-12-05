//go:build !router

package svc

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"nmb/internal/clock"
	"nmb/internal/iperfsrv"
	"nmb/internal/iperfsrv/ctlproto"
	"nmb/internal/netdsvc"
	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
	"nmb/internal/ooklasvc"
)

// bootDir is the unit's RuntimeDirectory, where it binds the boot id and uptime files.
const bootDir = "/run/nmb-iperf3"

// Fixed system places.
const (
	StateDir   = "/var/lib/nmb-iperf3"
	SocketPath = ctlproto.SocketPath
	passwdPath = "/etc/passwd"
	peerUser   = "nmbd"
	passwdMax  = 64 << 10
)

// ServeSystem is nmb-iperf3 --serve until SIGTERM or SIGINT.
func ServeSystem(stderr io.Writer) int {
	logf := func(code string) { _, _ = fmt.Fprintf(stderr, "nmb-iperf3: %s\n", code) }
	if lg, err := svclog.Open(obslog.CompSpeed(), svclog.Options{Out: stderr, Journal: svclog.OnJournal(os.Stderr), BootDir: bootDir}); err == nil {
		defer lg.Close()
		logf = func(code string) { lg.Logf("iperf3 %s", code) }
	}
	uid, ok := ooklasvc.LookupUID(readSmall(passwdPath), peerUser)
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
	v := &Service{Clock: clk, Store: Store{Dir: StateDir}, Netd: netdReport(clk), Listen: listenTCP, Logf: logf,
		Server: iperfsrv.New(iperfsrv.Deps{Clock: clk, CPU: iperfsrv.ProcessCPU, Logf: logf,
			Allowed: func(a netip.Addr) bool { return iperfsrv.LANPeer(a, iperfsrv.LocalPrefixes()) }})}
	v.Start(ctx)
	done := make(chan struct{})
	go func() { v.Run(ctx); close(done) }()
	err = ServeCtl(ctx, ln, []uint32{0, uid}, v)
	stop()
	<-done
	if err != nil {
		logf("serve " + err.Error())
		return 1
	}
	return 0
}

// listenTCP listens on port 5201 of every address (both families): the peer check and netd's
// firewall keep it to the owner's networks.
func listenTCP(ctx context.Context) (net.Listener, error) {
	var lc net.ListenConfig
	return lc.Listen(ctx, "tcp", ":"+strconv.Itoa(Port))
}

// netdReport sends firewall.iperf3.set over netd's socket (netdsvc.CallIperf3).
func netdReport(clk clock.Clock) Netd {
	dial := func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", netdsvc.SocketPath)
	}
	return func(ctx context.Context, open bool) string {
		r, err := netdsvc.CallIperf3(ctx, dial, clk, open)
		return firewallState(r, err)
	}
}

func firewallState(r netdsvc.Iperf3Reply, err error) string {
	switch {
	case err == netdsvc.ErrRefused || (err == nil && !r.Applied):
		return ctlproto.FirewallRefused
	case err != nil:
		return ctlproto.FirewallUnreachable
	case !r.Open:
		return ctlproto.FirewallClosed
	case !r.Enforce:
		return ctlproto.FirewallNotEnforced
	}
	return ctlproto.FirewallOpen
}

func readSmall(p string) []byte {
	f, err := os.Open(p) // #nosec G304 -- a fixed system file
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	b, _ := io.ReadAll(io.LimitReader(f, passwdMax))
	return b
}
