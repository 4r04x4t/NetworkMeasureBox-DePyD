package remote

import (
	"bytes"
	"context"
	"crypto/tls"
	"net/netip"
	"strconv"
	"testing"

	obslog "nmb/internal/obs/log"
	"nmb/internal/testbed/reserved"
)

// T-C03-89 (O-F04-158, O-F04-366): targets, default ports, encrypted only for TLS and the
// collector (HTTPS only, S-12d).
func TestTargets(t *testing.T) {
	ok := []struct {
		in   string
		kind string
		host string
		port int
	}{
		{"syslog+udp://" + reservedHost(), KindUDP, reservedHost(), 514},
		{"syslog+tcp://" + reservedHost(), KindTCP, reservedHost(), 514},
		{"syslog+tls://" + reservedHost(), KindTLS, reservedHost(), 6514},
		{"syslog+tls://" + reservedHost() + ":7000", KindTLS, reservedHost(), 7000},
		{"syslog+tls://192.0.2.10", KindTLS, "192.0.2.10", 6514},
		{"syslog+tcp://[2001:db8::1]:1514", KindTCP, "2001:db8::1", 1514},
		{"syslog+udp://[2001:db8::2]", KindUDP, "2001:db8::2", 514},
		{"collector", KindCollector, "", 0},
		{"", KindOff, "", 0},
	}
	for _, c := range ok {
		got, err := ParseTarget(c.in)
		if err != nil || got.Kind != c.kind || got.Host != c.host || got.Port != c.port {
			t.Errorf("%q: %+v %v", c.in, got, err)
		}
		if got.Encrypted() != (c.kind == KindTLS || c.kind == KindCollector) {
			t.Errorf("%q: encrypted %v", c.in, got.Encrypted())
		}
	}
	h, v6 := reservedHost(), reserved.IPv6(0, 1).String()
	bad := []string{"syslog://" + h, "syslog+tls://", "syslog+tls://" + h + ":0", "syslog+tls://" + h + ":65536",
		"syslog+tls://" + h + ":+1", "syslog+tls://" + h + ":01", "syslog+tcp://" + v6, "syslog+tcp://[" + v6,
		"syslog+tcp://[192.0.2.1]", "syslog+tls://u@syslog.example.test", "syslog+tls://" + h + "/p", "syslog+tls://-x.example.test",
		"syslog+tls://" + h + ":", "syslog+tls://[" + v6 + "%eth0]:1",
		"syslog+tls://" + string(bytes.Repeat([]byte("a"), 300))}
	for _, s := range bad {
		if _, err := ParseTarget(s); err == nil {
			t.Errorf("%q was accepted", s)
		}
	}
	for _, s := range []string{"info", "INFO", "Info", "iNfO"} {
		if l, note := obslog.ParseConfigLevel(s); l != obslog.LevelInfo || note != obslog.ConfigExact {
			t.Errorf("remote_level %q: %s %s", s, l, note)
		}
	}
}

// T-C03-19 (REQ-PP-0135, REQ-PP-0149, KF-0275): octet counting on TCP, MSG equal to the line,
// the log path's last_delivered_ts; a plain target that the owner did not confirm sends nothing
// (owner question Q2, provisional).
func TestTCPLogPath(t *testing.T) {
	ctx := testCtx(t)
	r := newTCPReceiver(t, nil)
	tgt := Target{Kind: KindTCP, Host: "192.0.2.10", Port: PortTCP, IP: true}
	s := New(Options{Clock: newClock(), Target: tgt, Level: obslog.LevelInfo, Hostname: "box", Dialer: mapDialer{r.addr()},
		PlainConfirmed: confirmAll})
	defer s.Close()
	for i := range 20 {
		s.Offer(line(obslog.LevelWarn, "netd", "e"+strconv.Itoa(i), "line", 42))
	}
	waitFor(t, ctx, "20 messages", func() bool { return len(r.all()) == 20 })
	for i, m := range r.all() {
		want := LogMessage(line(obslog.LevelWarn, "netd", "e"+strconv.Itoa(i), "line", 42), "box")
		if !bytes.Equal(m, want) {
			t.Fatalf("message %d:\n got %q\nwant %q", i, m, want)
		}
	}
	d := s.Details().(map[string]any)
	if d["encrypted"] != false || d["state"] != StateUp || d["log"].(map[string]any)["last_delivered_ts"] == nil {
		t.Errorf("details: %v", d)
	}
	un := New(Options{Clock: newClock(), Target: tgt, Level: obslog.LevelInfo, Dialer: mapDialer{r.addr()}})
	defer un.Close()
	un.Offer(line(obslog.LevelWarn, "netd", "never", "x", 1))
	if un.Details().(map[string]any)["state"] != StatePlainUnconfirmed || len(r.all()) != 20 {
		t.Errorf("an unconfirmed plain target: %v", un.Details())
	}
}

// T-C03-19: the log queue is bounded (1,024 lines, 1 MiB), debug and info dropped first, and
// Offer never waits for the network (the target is down).
func TestLogQueueBounds(t *testing.T) {
	s := New(Options{Clock: newClock(), Target: Target{Kind: KindTLS, Host: reservedHost(), Port: PortTLS},
		Level: obslog.LevelDebug, Dialer: failDialer{}})
	defer s.Close()
	deadline := testCtx(t)
	for i := range 5000 {
		lvl := obslog.LevelDebug
		if i%5 == 0 {
			lvl = obslog.LevelWarn
		}
		s.Offer(line(lvl, "netd", "flood", strconv.Itoa(i), 1))
	}
	if deadline.Err() != nil {
		t.Fatal("Offer waited")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	warn := 0
	for _, it := range s.logQ.items {
		if it.level == obslog.LevelWarn {
			warn++
		}
	}
	if len(s.logQ.items) != LogQueueLines || warn != 1000 || s.logQ.dropped != 5000-LogQueueLines {
		t.Errorf("queue %d lines, %d warn, %d dropped", len(s.logQ.items), warn, s.logQ.dropped)
	}
}

// T-C03-89 and T-C03-19: TLS with octet counting; an IP-literal target is accepted only with that
// address as an IP SAN, a host name only when the certificate names it; a refused certificate is
// tls_verify_failed and nothing is ever sent in plain.
func TestTLSTargets(t *testing.T) {
	ctx := testCtx(t)
	ip := netip.MustParseAddr("192.0.2.10")
	cases := []tlsCase{
		{"ip-san", Target{Kind: KindTLS, Host: ip.String(), Port: 6514, IP: true}, nil, []netip.Addr{ip}, true},
		{"ip-without-san", Target{Kind: KindTLS, Host: ip.String(), Port: 6514, IP: true}, []string{ip.String()}, nil, false},
		{"name", Target{Kind: KindTLS, Host: reservedHost(), Port: 6514}, []string{reservedHost()}, nil, true},
		{"wrong-name", Target{Kind: KindTLS, Host: reservedHost(), Port: 6514}, []string{"other.example.com"}, nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { runTLSCase(t, ctx, c) })
	}
}

type tlsCase struct {
	name   string
	target Target
	dns    []string
	ips    []netip.Addr
	ok     bool
}

func runTLSCase(t *testing.T, ctx context.Context, c tlsCase) {
	pool, cfg := testCA(t, c.dns, c.ips)
	r := newTCPReceiver(t, cfg)
	s := New(Options{Clock: newClock(), Target: c.target, Level: obslog.LevelInfo, Hostname: "box",
		Dialer: mapDialer{r.addr()}, RootCAs: pool})
	defer s.Close()
	s.Offer(line(obslog.LevelInfo, "web", "tls_line", "over tls", 7))
	if c.ok {
		waitFor(t, ctx, "the message", func() bool { return len(r.all()) == 1 })
		if d := s.Details().(map[string]any); d["encrypted"] != true || d["state"] != StateUp {
			t.Errorf("details: %v", d)
		}
		return
	}
	waitFor(t, ctx, "the refusal", func() bool { return s.Details().(map[string]any)["state"] == StateTLSVerifyFailed })
	if len(r.all()) != 0 {
		t.Error("a message reached a target whose certificate was refused")
	}
}

// T-C03-89 (brief section 7): remote_target speaks TLS 1.2 or later with ECDHE AEAD suites only:
// its ClientHello offers no older version and no other TLS 1.2 suite, and a receiver that offers
// only TLS 1.1 or only CBC suites is refused and never gets a line.
func TestTLSWeakReceiverRefused(t *testing.T) {
	ctx := testCtx(t)
	ip := netip.MustParseAddr("192.0.2.10")
	weak := map[string]func(*tls.Config){
		"tls1.1": func(c *tls.Config) {
			c.MinVersion = tls.VersionTLS10 // #nosec G402 -- the weak receiver the sink must refuse
			c.MaxVersion = tls.VersionTLS11 // #nosec G402 -- the weak receiver the sink must refuse
		},
		"cbc": func(c *tls.Config) {
			c.MaxVersion = tls.VersionTLS12                                                                                  // #nosec G402 -- TLS 1.2 only, so the CBC suites below are what it offers
			c.CipherSuites = []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA, tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA256} // #nosec G402 -- the weak receiver the sink must refuse
		},
	}
	for name, weaken := range weak {
		t.Run(name, func(t *testing.T) {
			pool, cfg := testCA(t, nil, []netip.Addr{ip})
			weaken(cfg)
			hellos := recordHellos(cfg)
			r := newTCPReceiver(t, cfg)
			s := New(Options{Clock: newClock(), Target: Target{Kind: KindTLS, Host: ip.String(), Port: 6514, IP: true},
				Level: obslog.LevelInfo, Hostname: "box", Dialer: mapDialer{r.addr()}, RootCAs: pool})
			defer s.Close()
			s.Offer(line(obslog.LevelInfo, "web", "tls_line", "over weak tls", 7))
			var h *tls.ClientHelloInfo
			select {
			case h = <-hellos:
			case <-ctx.Done():
				t.Fatal("no ClientHello")
			}
			checkHello(t, h)
			waitFor(t, ctx, "the closed handshake", func() bool { return r.endedAny() })
			if len(r.all()) != 0 || s.Details().(map[string]any)["state"] == StateUp {
				t.Errorf("a weak receiver was accepted: %d messages, details %v", len(r.all()), s.Details())
			}
		})
	}
}

// recordHellos makes the receiver hand over the ClientHellos it gets (the first 16).
func recordHellos(cfg *tls.Config) <-chan *tls.ClientHelloInfo {
	hellos := make(chan *tls.ClientHelloInfo, 16)
	cfg.GetConfigForClient = func(h *tls.ClientHelloInfo) (*tls.Config, error) {
		select {
		case hellos <- h:
		default:
		}
		return nil, nil
	}
	return hellos
}

// checkHello: no version below TLS 1.2 offered, and every TLS 1.2 suite offered is ECDHE with AEAD.
func checkHello(t *testing.T, h *tls.ClientHelloInfo) {
	t.Helper()
	for _, v := range h.SupportedVersions {
		if v < tls.VersionTLS12 {
			t.Errorf("offered %s", tls.VersionName(v))
		}
	}
	allowed := map[uint16]bool{}
	for _, id := range tlsSuites() {
		allowed[id] = true
	}
	for _, id := range h.CipherSuites {
		if id >= 0x1301 && id <= 0x1305 { // TLS 1.3 suites are AEAD with (EC)DHE by design
			continue
		}
		if !allowed[id] && id != 0x00ff { // 0x00ff: the renegotiation SCSV, not a suite
			t.Errorf("offered %s", tls.CipherSuiteName(id))
		}
	}
}
