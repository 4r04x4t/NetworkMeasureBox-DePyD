//go:build !router

package proxy

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"nmb/internal/ipc/peercred"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	absvc "nmb/internal/adblock/svc"
	"nmb/internal/adblock/upstream"
	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
	"nmb/internal/ooklasvc"
)

// bootDir is the unit's RuntimeDirectory, where it binds the boot id and uptime files.
const bootDir = "/run/nmb-proxy"

// The machine's places.
const (
	SocketPath = "/run/nmb-proxy/ctl.sock"
	StateDir   = "/var/lib/nmb-proxy"
	lanFile    = "/run/nmb-netd/lan.json" // netd's published owner LAN (and AP) segments
	passwdPath = "/etc/passwd"
	peerUser   = "nmbd"
	ioBound    = 2 * time.Second
	followTick = 10 * time.Second
)

// segments are the owner networks of lan.json: the LAN and its extra segments.
func segments() []Segment {
	l, ok := absvc.ReadLAN(lanFile)
	if !ok {
		return nil
	}
	var out []Segment
	for _, x := range append([]absvc.LAN{l}, l.ExtraSegments()...) {
		if p, err := netip.ParsePrefix(x.Addr); err == nil {
			out = append(out, Segment{Link: x.Link, Addr: p.Addr()})
		}
	}
	return out
}

// ServeSystem is nmb-proxy --serve until SIGTERM or SIGINT.
func ServeSystem(stderr io.Writer) int {
	logf := func(code string) { _, _ = fmt.Fprintf(stderr, "nmb-proxy: %s\n", code) }
	lg, lerr := svclog.Open(obslog.CompRemote(), svclog.Options{Out: stderr, Journal: svclog.OnJournal(os.Stderr), BootDir: bootDir})
	if lerr == nil {
		defer lg.Close()
		logf = func(code string) { lg.Logf("proxy %s", code) }
	}
	b, _ := os.ReadFile(passwdPath) // #nosec G304 -- a fixed place
	uid, ok := ooklasvc.LookupUID(b, peerUser)
	if !ok {
		logf("refused: no_user " + peerUser)
		return 1
	}
	_ = os.Remove(SocketPath)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: SocketPath, Net: "unix"})
	if err != nil {
		logf("refused: listen " + err.Error())
		return 1
	}
	if err := os.Chmod(SocketPath, 0o666); err != nil { // #nosec G302 -- SO_PEERCRED is the gate
		logf("refused: chmod")
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	srv := &Server{Ports: nil, Own: upstream.OwnAddrs, Now: time.Now, After: time.After, Logf: logf, Random: func(p []byte) error { _, err := rand.Read(p); return err },
		Resolve: func(ctx context.Context, h string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", h)
		},
		Dial: func(ctx context.Context, ap netip.AddrPort) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", ap.String())
		}}
	v := &Service{Server: srv, Store: Store{Dir: StateDir}, Segments: segments, Bind: BindTo,
		Tick: func() <-chan time.Time { return time.After(followTick) }}
	v.Load()
	srv.Creds = func() Credentials { s := v.Settings(); return Credentials{User: s.User, Hash: s.Hash} }
	srv.Ports = func() []uint16 { return v.Settings().Ports }
	done := make(chan struct{})
	go func() { v.Run(ctx); close(done) }()
	err = serveCtl(ctx, ln, []uint32{0, uid}, v)
	stop()
	<-done
	if err != nil {
		logf("serve " + err.Error())
		return 1
	}
	return 0
}

func serveCtl(ctx context.Context, ln *net.UnixListener, peers []uint32, v *Service) error {
	stop := context.AfterFunc(ctx, func() { _ = ln.Close() })
	defer stop()
	for {
		c, err := ln.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			continue
		}
		handleCtl(ctx, c, peers, v)
	}
}

func handleCtl(ctx context.Context, c *net.UnixConn, peers []uint32, v *Service) {
	defer func() { _ = c.Close() }()
	if uid, ok := peerUID(c); !ok || !slices.Contains(peers, uid) {
		v.Server.log(peercred.Refusal("proxy_peer_refused", c, peercred.ProcComm))
		return
	}
	_ = c.SetDeadline(time.Now().Add(ioBound))
	line, err := bufio.NewReaderSize(c, CtlMax+1).ReadSlice('\n')
	rep := CtlReply{Code: "invalid"}
	if err == nil {
		if r, ok := DecodeCtl(line); ok {
			rep = v.Call(ctx, r)
		}
	}
	b, _ := json.Marshal(rep)
	_, _ = c.Write(append(b, '\n'))
}

func peerUID(c *net.UnixConn) (uint32, bool) {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0, false
	}
	var cred *syscall.Ucred
	var cerr error
	if err := raw.Control(func(fd uintptr) {
		cred, cerr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED) // #nosec G115 -- a descriptor
	}); err != nil || cerr != nil || cred == nil {
		return 0, false
	}
	return cred.Uid, true
}
