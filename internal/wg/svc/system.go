//go:build !router

package svc

import (
	"context"
	"fmt"
	"io"
	absvc "nmb/internal/adblock/svc"
	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
	"os"
	"os/signal"
	"syscall"

	"nmb/internal/clock"
	"nmb/internal/ooklasvc"
	"nmb/platform/linux/rtnl"
	"nmb/platform/linux/wgnl"
)

// Fixed system places.
const (
	StateDir   = "/var/lib/nmb-wg"
	runDir     = "/run/nmb-wg" // RuntimeDirectory: the socket and level.json
	passwdPath = "/etc/passwd"
	peerUser   = "nmbd"
	botUser    = "nmb-bot"
	// syncedFlag is systemd-timesyncd's mark of a synchronised clock; without it handshake
	// times are not shown as measured (brief N-13 4.5).
	syncedFlag = "/run/systemd/timesync/synchronized"
)

// ServeSystem is nmb-wg --serve until SIGTERM or SIGINT.
func ServeSystem(stderr io.Writer) int {
	logf := func(code string) { _, _ = fmt.Fprintf(stderr, "nmb-wg: %s\n", code) }
	lg, lerr := svclog.Open(obslog.CompVpn(), svclog.Options{Out: stderr,
		Journal: svclog.OnJournal(os.Stderr), RunDir: runDir})
	if lerr == nil {
		defer lg.Close()
		logf = func(code string) { lg.Logf("%s", code) }
	} else {
		logf("log_unstructured " + lerr.Error())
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
	s := &Service{Clock: clock.New(nil, nil), Store: Store{Dir: StateDir}, Logf: logf, Synced: synced, LANFile: absvc.LANFile,
		Netd: NetdSocketClient{Path: NetdSocket}}
	if lerr == nil {
		s.LogSvc = lg
	}
	closeK := s.openKernel(ctx)
	defer closeK()
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	srv := &Server{Listener: ln, PeerUIDs: []uint32{0, uid}, Svc: s}
	if bu, ok := ooklasvc.LookupUID(b, botUser); ok && bu != 0 && bu != uid {
		srv.BotUIDs = []uint32{bu}
	}
	err = srv.Serve(ctx)
	stop()
	<-done
	if err != nil {
		logf("serve " + err.Error())
		return 1
	}
	return 0
}

// openKernel opens both netlink sockets; a kernel without the wireguard family leaves the
// service unsupported with the reason (the family lookup loads the module where it can).
func (s *Service) openKernel(ctx context.Context) func() {
	rt, err := rtnl.Open()
	if err != nil {
		s.Reason = "netlink_" + Code(err)
		return func() {}
	}
	c, cancel := s.call(ctx)
	defer cancel()
	wg, err := wgnl.Open(c)
	if err != nil {
		_ = rt.Close()
		s.Reason = "no_kernel_module"
		if Code(err) != "not_found" {
			s.Reason = "netlink_" + Code(err)
		}
		return func() {}
	}
	s.Kernel = &System{RT: rt, WG: wg}
	return func() { _ = wg.Close(); _ = rt.Close() }
}

func synced() bool {
	_, err := os.Lstat(syncedFlag)
	return err == nil
}
