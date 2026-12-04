//go:build !router

package svc

import (
	"context"
	"fmt"
	"io"
	"net/netip"
	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"nmb/internal/adblock/lists"
	"nmb/internal/adblock/upstream"
	"nmb/internal/clock"
	"nmb/internal/netd/dhcpd"
	"nmb/internal/ooklasvc"
)

// Fixed system places.
const (
	StateDir   = "/var/lib/nmb-adblock"
	runDir     = "/run/nmb-adblock" // RuntimeDirectory: the socket and level.json
	passwdPath = "/etc/passwd"
	peerUser   = "nmbd"
)

// ServeSystem is nmb-adblock --serve until SIGTERM or SIGINT.
func ServeSystem(stderr io.Writer) int {
	logf := func(code string) { _, _ = fmt.Fprintf(stderr, "nmb-adblock: %s\n", code) }
	lg, lerr := svclog.Open(obslog.CompAdblock(), svclog.Options{Out: stderr,
		Journal: obslog.JournalMatches(os.Getenv("JOURNAL_STREAM"), os.Stderr), RunDir: runDir})
	if lerr == nil {
		defer lg.Close()
		logf = func(code string) { lg.Logf("%s", code) }
	} else {
		logf("log_unstructured " + lerr.Error())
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
	s := New(clk, Store{Dir: StateDir})
	s.Logf = logf
	if lerr == nil {
		s.LogSvc = lg
	}
	s.Resolver = func() []netip.Addr { return dhcpd.DNSFrom(readSmall) }
	s.Own = upstream.OwnAddrs
	s.Fetcher = &lists.Fetcher{Agent: identity() + " (adblock)", Own: upstream.OwnAddrs, Now: clk.Wall}
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	srv := &Server{Listener: ln, PeerUIDs: []uint32{0, uid}, Svc: s}
	err = srv.Serve(ctx)
	stop()
	<-done
	if err != nil {
		logf("serve " + err.Error())
		return 1
	}
	return 0
}

func readSmall(p string) []byte {
	b, _ := readFile(p, 64<<10)
	return b
}

// identity is the own user agent's name and version, as nmbd's (fulld.Identity): the first 12
// hex digits of the build's revision, or the name alone.
func identity() string {
	const name = "NetworkMeasureBox"
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return name
	}
	for _, st := range info.Settings {
		if st.Key == "vcs.revision" && len(st.Value) >= 12 && hex12(st.Value[:12]) {
			return name + "/" + st.Value[:12]
		}
	}
	return name
}

func hex12(v string) bool {
	for i := range len(v) {
		if c := v[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
