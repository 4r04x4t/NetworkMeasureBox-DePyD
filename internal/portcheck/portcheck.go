// Package portcheck is the owner's outbound port check (package G3b; Python reference
// speed/port_checker.py, /api/portcheck): it opens TCP connections from the box to a fixed table
// of outside hosts on the ports operators block or shape most often, sends one small request on
// each and compares the rate of each port with that of port 443.
//
// The hosts and ports are fixed in this package: no request names a host or a port, so the
// check can never be used as a relay or a scanner. What was not measured is absent: when port
// 443 gives no rate there is no baseline and every port that answered is "unknown" (Python
// made up 5 Mbit/s there).
package portcheck

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"syscall"
	"time"

	"nmb/internal/clock"
)

// Verdicts of one port (data; the page translates them).
const (
	VerdictOK        = "ok"
	VerdictThrottled = "throttled"
	VerdictBlocked   = "blocked"
	VerdictError     = "error"
	VerdictUnknown   = "unknown" // it answered, but there is no baseline to compare with
)

// Bounds (Python: 3.5 s to connect, 2.5 s to read; throttled under 60 % of the baseline).
const (
	BaselinePort   = 443
	ConnectLimit   = 3500 * time.Millisecond
	ReadLimit      = 2500 * time.Millisecond
	throttledRatio = 0.60
	maxRead        = 256 << 10 // bytes read from one answer at most
	readChunk      = 8 << 10
	dnsLenBytes    = 2
)

// Target is one fixed outside end of the table.
type Target struct {
	Port int    `json:"port"`
	Host string `json:"host"`
}

// Endpoint is host:port.
func (t Target) Endpoint() string { return net.JoinHostPort(t.Host, strconv.Itoa(t.Port)) }

// Targets is Python's table, in Python's order (DEFAULT_PORTS): Cloudflare's resolver answers
// HTTP on 80, 443 and 8443, Google's resolver DNS on 53, portquiz.net every TCP port (for 8080,
// SSH, SIP and BitTorrent). The baseline (443) is measured first.
func Targets() []Target {
	return []Target{
		{80, "1.1.1.1"}, {443, "1.1.1.1"}, {8080, "portquiz.net"}, {8443, "1.1.1.1"},
		{53, "8.8.8.8"}, {22, "portquiz.net"}, {5060, "portquiz.net"}, {6881, "portquiz.net"},
	}
}

// Result is one port's outcome. BPS, BaselineBPS and Ratio are absent when not measured.
type Result struct {
	Port        int      `json:"port"`
	Endpoint    string   `json:"endpoint"`
	BPS         *int64   `json:"bps,omitempty"`
	BaselineBPS *int64   `json:"baseline_bps,omitempty"`
	Ratio       *float64 `json:"ratio,omitempty"`
	Verdict     string   `json:"verdict"`
}

// Dialer opens a TCP connection (net.Dialer.DialContext in nmbd).
type Dialer func(ctx context.Context, network, addr string) (net.Conn, error)

// NetDialer is the system's dialer (resolves the table's names through the box's resolver).
func NetDialer() Dialer {
	var d net.Dialer
	return d.DialContext
}

// dnsQuery is Python's A query for example.com (IANA's reserved name), id 0xaabb, RD set.
var dnsQuery = []byte("\xaa\xbb\x01\x00\x00\x01\x00\x00\x00\x00\x00\x00\x07example\x03com\x00\x00\x01\x00\x01")

// errBlocked: the connection timed out, was refused or reset.
var errBlocked = errors.New("blocked")

// probe connects to t and measures the rate of one request and its answer: a DNS query over
// TCP on 53, an HTTP GET elsewhere. The rate counts the bytes sent and read over the time from
// the connection to the end of the answer.
func probe(ctx context.Context, clk clock.Clock, dial Dialer, t Target) (int64, error) {
	cctx, cancel := clk.WithTimeout(ctx, ConnectLimit)
	c, err := dial(cctx, "tcp", t.Endpoint())
	cancel()
	if err != nil {
		return 0, classify(ctx, err)
	}
	defer func() { _ = c.Close() }()
	rctx, cancel := clk.WithTimeout(ctx, ReadLimit)
	defer cancel()
	stop := context.AfterFunc(rctx, func() { _ = c.Close() }) // ends a blocked write or read
	defer stop()
	start := clk.Mono()
	var n int64
	if t.Port == 53 {
		n, err = askDNS(c)
	} else {
		n, err = askHTTP(c, t.Host)
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	switch {
	case err == nil:
	case rctx.Err() != nil && n == 0: // no answer in time (Python: a timeout is blocked)
		return 0, errBlocked
	case rctx.Err() == nil: // the HTTP probe reads on till the limit: that is its answer
		return 0, classify(ctx, err)
	}
	d := clk.Mono().Sub(start)
	if d < time.Millisecond {
		d = time.Millisecond
	}
	return int64(float64(n*8) / d.Seconds()), nil
}

func askDNS(c net.Conn) (int64, error) {
	msg := binary.BigEndian.AppendUint16(nil, uint16(len(dnsQuery))) // #nosec G115 -- a fixed 29 bytes
	msg = append(msg, dnsQuery...)
	if _, err := c.Write(msg); err != nil {
		return 0, err
	}
	var head [dnsLenBytes]byte
	if _, err := io.ReadFull(c, head[:]); err != nil {
		return 0, err
	}
	body := make([]byte, binary.BigEndian.Uint16(head[:]))
	if _, err := io.ReadFull(c, body); err != nil {
		return 0, err
	}
	return int64(dnsLenBytes + len(body)), nil
}

func askHTTP(c net.Conn, host string) (int64, error) {
	req := "GET / HTTP/1.1\r\nHost: " + host + "\r\nUser-Agent: NMB/1.0\r\nConnection: close\r\n\r\n"
	if _, err := io.WriteString(c, req); err != nil {
		return 0, err
	}
	got, err := io.CopyBuffer(io.Discard, io.LimitReader(c, maxRead), make([]byte, readChunk))
	return int64(len(req)) + got, err
}

// classify: a timeout, a refusal or a reset is blocked; anything else (no route, no name) an
// error. A run's own end is returned as is.
func classify(ctx context.Context, err error) error {
	var ne net.Error
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout(),
		errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, syscall.ECONNRESET):
		return errBlocked
	}
	return err
}

// judge is a port's result from its rate (or error) and the baseline (0: none).
func judge(t Target, bps int64, err error, baseline int64) Result {
	r := Result{Port: t.Port, Endpoint: t.Endpoint()}
	if baseline > 0 {
		b := baseline
		r.BaselineBPS = &b
	}
	switch {
	case errors.Is(err, errBlocked):
		r.Verdict = VerdictBlocked
	case err != nil:
		r.Verdict = VerdictError
	case baseline <= 0:
		r.BPS, r.Verdict = &bps, VerdictUnknown
	default:
		ratio := float64(int64(float64(bps)/float64(baseline)*1000+0.5)) / 1000
		r.BPS, r.Ratio, r.Verdict = &bps, &ratio, VerdictOK
		if ratio < throttledRatio {
			r.Verdict = VerdictThrottled
		}
	}
	return r
}
