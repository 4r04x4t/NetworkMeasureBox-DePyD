//go:build !router

package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"nmb/internal/clock"
	"nmb/internal/collector/auth"
	"nmb/internal/collector/logstore"
	"nmb/internal/collector/pages"
	"nmb/internal/collector/server"
	"nmb/internal/collector/settings"
	"nmb/internal/collector/store"
	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/svclog"
	"nmb/internal/redact"
)

// DefaultPort is the HTTPS port: above 1024, so the service needs no capability.
const DefaultPort = 8600

// Log event codes of serve.
const (
	evStart      = "collector_start"
	evSettings   = "collector_settings_broken"
	evStop       = "collector_stop"
	evNoPassword = "collector_no_password"
)

type serveFlags struct {
	host, cert, key, names, trust string
	port                          int
	plain                         bool
	maxBody                       int64
	keepDays, quietHours          int64
	logKeepDays, logsMaxBytes     int64
	auditKeepDays                 int64
}

// The log line defaults (brief 7.3, Q-3): 30 days, 8 GiB in all.
const (
	defLogKeepDays  = 30
	defAuditKeepDay = 365 // Q-3
	minLogsMaxBytes = 64 << 20
)

func parseServe(e env, args []string) (serveFlags, bool) {
	var f serveFlags
	fs := newFlags(e)
	fs.StringVar(&f.host, "host", "", "listen address (default: every address; with --plain: 127.0.0.1)")
	fs.IntVar(&f.port, "port", DefaultPort, "listen port")
	fs.StringVar(&f.cert, "cert", "", "certificate file (PEM)")
	fs.StringVar(&f.key, "key", "", "key file (PEM)")
	fs.BoolVar(&f.plain, "plain", false, "plain HTTP, loopback only, for a TLS proxy on this machine")
	fs.StringVar(&f.names, "name", "", "host names for the self-signed certificate, comma-separated")
	fs.StringVar(&f.trust, "trust-proxy", "", "the proxy address whose X-Forwarded-For is read")
	fs.Int64Var(&f.maxBody, "max-body", 0, "largest upload in bytes (default and most 8 MiB)")
	fs.Int64Var(&f.keepDays, "keep-days", 0, "delete measurements older than this many days, once a day (0: keep all)")
	fs.Int64Var(&f.quietHours, "quiet-hours", 24, "warn in the log about a box silent this long (0: off)")
	fs.Int64Var(&f.logKeepDays, "log-keep-days", defLogKeepDays, "delete box log lines older than this many days, once a day (0: keep until a cap)")
	fs.Int64Var(&f.auditKeepDays, "audit-keep-days", defAuditKeepDay, "delete maintenance audit records older than this many days, rotated streams too, once a day (0: keep all)")
	fs.Int64Var(&f.logsMaxBytes, "logs-max-bytes", logstore.DefaultCaps().Total, "box log lines of all boxes together, in bytes")
	if fs.Parse(args) != nil || fs.NArg() != 0 || f.logKeepDays < 0 || f.logKeepDays > 36500 || f.auditKeepDays < 0 || f.auditKeepDays > 36500 || f.logsMaxBytes < minLogsMaxBytes || f.keepDays < 0 || f.keepDays > 36500 || f.quietHours < 0 || f.quietHours > 8760 || f.port < 1 || f.port > 65535 || (f.cert == "") != (f.key == "") {
		return f, false
	}
	return f, true
}

// listenHost refuses plain HTTP off loopback: there is no plain listener anywhere else.
func (f serveFlags) listenHost() (string, error) {
	if !f.plain {
		return f.host, nil
	}
	if f.host == "" {
		return "127.0.0.1", nil
	}
	a, err := netip.ParseAddr(f.host)
	if err != nil || !a.IsLoopback() {
		return "", errors.New("plain HTTP only on a loopback address; give a certificate or use the self-signed one")
	}
	return f.host, nil
}

func runServe(e env, args []string) int {
	f, ok := parseServe(e, args)
	if !ok {
		return usage(e.stderr)
	}
	host, err := f.listenHost()
	if err != nil {
		return fail(e, "%v", err)
	}
	if err := checkServeFolder(e.data); err != nil {
		return fail(e, "%v", err)
	}
	lock, err := lockFolder(e.data)
	if err != nil {
		return fail(e, "%v", err)
	}
	defer func() { _ = lock.Close() }()
	if err := serve(e, f, net.JoinHostPort(host, strconv.Itoa(f.port))); err != nil {
		return fail(e, "%v", err)
	}
	return exitOK
}

func serve(e env, f serveFlags, addr string) error {
	clk := clock.New(nil, nil)
	lg, err := svclog.Open(obslog.CompCollectorSrv(), svclog.Options{Clock: clk, Out: e.stderr, Journal: svclog.OnJournal(os.Stderr)})
	if err != nil {
		return err
	}
	defer lg.Close()
	log := lg.Logger()
	hold, err := settings.NewHolder(e.data, clk, func(broken bool) {
		log.Warn(evSettings, "collector.json changed", obslog.Bool("broken", broken))
	})
	if err != nil {
		return err
	}
	st, err := store.Open(e.data)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	logs, err := logstore.Open(e.data, f.logCaps())
	if err != nil {
		return err
	}
	defer func() { _ = logs.Close() }()
	var srv *server.Server
	o, err := serveOptions(e, f, clk, hold, st, logs, log, func(r *http.Request) string { return srv.PeerKey(r) })
	if err != nil {
		return err
	}
	ln, err := listen(e, f, addr, hold)
	if err != nil {
		return err
	}
	log.Info(evStart, "collector listening", obslog.Bool("tls", !f.plain))
	srv = server.New(o)
	if snap, ok := hold.Current(); ok && snap.AdminPassword == "" {
		log.Warn(evNoPassword, "no admin password: the pages answer 503 until nmb-collector set-password")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	u := newUpkeep(st, clk, log, f.keepDays, f.quietHours)
	u.logs, u.logKeepDays = logs, int(f.logKeepDays)
	u.auditKeepDays = f.auditKeepDays
	go u.run(ctx)
	return serveUntilSignal(e.clk, srv.HTTPServer(), ln, log)
}

// logCaps are the log caps with the --logs-max-bytes of the flags.
func (f serveFlags) logCaps() logstore.Caps {
	c := logstore.DefaultCaps()
	c.Total = f.logsMaxBytes
	return c
}

// serveOptions builds the server's options: the store, the log lines with the shape scrub of
// brief 12.4, the pages.
func serveOptions(e env, f serveFlags, clk clock.Clock, hold *settings.Holder, st *store.Store, logs *logstore.Store,
	log *obslog.Logger, peer func(*http.Request) string) (server.Options, error) {
	scrub, err := redact.BuildScrubber(redact.ProfileLog, nil)
	if err != nil {
		return server.Options{}, err
	}
	o := server.Options{Clock: clk, Settings: hold, Store: st, Log: log, MaxBody: f.maxBody, Space: server.StatSpace(e.data),
		Logs: logs, LogCaps: f.logCaps(), Scrub: scrub.Scrub}
	o.Pages = pages.New(pages.Options{Store: st, Logs: logs, Settings: hold, Gate: auth.NewGate(clk), Now: e.clk.Wall, Peer: peer})
	if f.trust != "" {
		if o.TrustProxy, err = netip.ParseAddr(f.trust); err != nil {
			return server.Options{}, errors.New("--trust-proxy is not an address")
		}
	}
	return o, nil
}

// listen opens the listener with the connection limits, TLS unless --plain.
func listen(e env, f serveFlags, addr string, hold *settings.Holder) (net.Listener, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	ln = server.LimitListener(ln)
	if f.plain {
		return ln, nil
	}
	cert, err := certificate(e, f, hold)
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	_, _ = fmt.Fprintln(e.stdout, "nmb-collector: TLS certificate SHA-256 "+server.Fingerprint(cert))
	return tls.NewListener(ln, server.TLSConfig(cert)), nil
}

// certificate is the flags' pair, else the settings' pair, else the folder's self-signed one.
func certificate(e env, f serveFlags, hold *settings.Holder) (tls.Certificate, error) {
	if f.cert != "" {
		return server.LoadPair(f.cert, f.key)
	}
	if snap, ok := hold.Current(); ok && snap.TLSCert != "" {
		return server.LoadPair(snap.TLSCert, snap.TLSKey)
	}
	var names []string
	if f.names != "" {
		names = strings.Split(f.names, ",")
	}
	return server.SelfSigned(e.data, names, e.now())
}

// serveUntilSignal serves until SIGTERM or SIGINT, then lets requests in progress end (at most 30 s).
func serveUntilSignal(clk clock.Clock, srv *http.Server, ln net.Listener, log *obslog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := clk.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	log.Info(evStop, "collector stopping")
	return srv.Shutdown(sctx)
}
