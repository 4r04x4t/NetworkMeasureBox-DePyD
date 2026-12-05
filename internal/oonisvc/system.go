//go:build !router

package oonisvc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"nmb/internal/clock"
	"nmb/internal/ooklasvc"
	"nmb/internal/ooni"
)

// The service's places (packaging/systemd/nmb-ooni.service).
const (
	// Home is the service user's folder (StateDirectory=nmb-ooni/home): the program and its
	// state; nobody else reads it.
	Home       = "/var/lib/nmb-ooni/home"
	homeMode   = 0o700 // StateDirectoryMode= is the reports folder's (0750); the home is ours only
	peerUser   = "nmbd"
	passwdPath = "/etc/passwd"
	passwdMax  = 1 << 20
	// fetchBound bounds one download of the program.
	fetchBound = 15 * time.Minute
)

// HTTPGetter is a getter with verified TLS, no proxy from the environment and a bound.
func HTTPGetter() ooni.Getter {
	c := &http.Client{Timeout: fetchBound, Transport: &http.Transport{Proxy: nil, ForceAttemptHTTP2: true}}
	return func(ctx context.Context, url string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		return c.Do(req)
	}
}

// ServeSystem is nmb-ooni --serve: the machine's pinned asset, nmbd's uid, the socket (mode
// 0666: the peer's uid is the gate), then Serve until SIGTERM or SIGINT.
func ServeSystem(stderr io.Writer) int {
	logf := func(code string) { _, _ = fmt.Fprintf(stderr, "nmb-ooni: %s\n", code) }
	refuse := func(why string, err error) int {
		_, _ = fmt.Fprintf(stderr, "nmb-ooni: refused: %s: %v\n", why, err)
		return 1
	}
	a, ok := ooni.AssetFor(runtime.GOARCH, goarm())
	if !ok {
		return refuse("no_program_for_machine", errors.New(runtime.GOARCH))
	}
	pw, err := os.ReadFile(passwdPath)
	if err != nil || len(pw) > passwdMax {
		return refuse("no_passwd", err)
	}
	uid, ok := ooklasvc.LookupUID(pw, peerUser)
	if !ok {
		return refuse("no_user", errors.New(peerUser))
	}
	_ = os.Remove(SocketPath) // a stale socket of an earlier start in our own runtime folder
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: SocketPath, Net: "unix"})
	if err != nil {
		return refuse("listen", err)
	}
	if err := os.Chmod(SocketPath, 0o666); err != nil { // #nosec G302 -- SO_PEERCRED is the gate
		return refuse("socket_mode", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := os.Chmod(Home, homeMode); err != nil { // #nosec G302 -- the service home folder needs x for its group
		return refuse("home_mode", err)
	}
	clk := clock.New(nil, nil)
	p := &Program{Dir: Home, Asset: a, Get: HTTPGetter(), Logf: logf}
	r := &Runner{Program: p, Reports: ooni.ReportsDir, Home: Home, Clock: clk, Start: ExecStarter(Home, clk), Logf: logf}
	s := &Server{Listener: ln, PeerUID: uid, Program: p, Runner: r, Clock: clk, Logf: logf}
	logf("ooni_svc_started " + filepath.Base(a.Name))
	if err := s.Serve(ctx); err != nil {
		return refuse("serve", err)
	}
	return 0
}

// goarm is the build's GOARM level ("7" of "7,softfloat"); empty off arm.
func goarm() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, s := range bi.Settings {
		if s.Key == "GOARM" {
			v, _, _ := strings.Cut(s.Value, ",")
			return v
		}
	}
	return ""
}
