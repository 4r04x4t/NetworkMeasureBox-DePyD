// Package brokered is the router's Cloudflare and fast.com download test (package RTHTTPS-2).
// nmbd on the router links no TLS, so every request goes through the HTTPS broker
// (internal/fetchspool, /usr/libexec/nmb-fetch). The test's bytes are fetched in the broker's
// count mode: the broker counts and drops them, so they never sit in RAM, a file or nmbd. The
// time is the broker's /proc/uptime around each fetch (centiseconds, TLS handshake included),
// so a row is marked "lower precision (router)" in its record. Download only: an upload body
// would have to sit in the router's tmpfs. One stream: the router's memory (RTMEM).
package brokered

import (
	"context"
	"errors"
	"strconv"

	"nmb/internal/fetchspool"
	"nmb/internal/speed"
)

// Engine codes and the version of the rows (engine_version).
const (
	CodeCloudflare = "cloudflare"
	CodeFastcom    = "fastcom"
	Version        = "router-broker-1"
	// Precision is the record's mark of every row of this package.
	Precision = "lower precision (router)"
)

// Sizes of the two fetches: a probe, then a fetch sized to last about targetCentis.
const (
	probeBytes   = 1 << 20
	MaxBytes     = 50 << 20
	targetCentis = 800
)

// Fetcher is the broker (fetchspool.Client).
type Fetcher interface {
	Do(ctx context.Context, r fetchspool.Request) ([]byte, error)
	Count(ctx context.Context, host, path string, limit int) (fetchspool.Counted, error)
}

// Engine is one of the two services.
type Engine struct {
	code string
	f    Fetcher
	// where finds the service's server and its download path for n bytes.
	where func(ctx context.Context, f Fetcher) (server, error)
}

// server is where the bytes come from and what the row says of it.
type server struct {
	host, name, location string
	path                 func(n int) string
}

// NewCloudflare is speed.cloudflare.com's download test.
func NewCloudflare(f Fetcher) *Engine {
	return &Engine{code: CodeCloudflare, f: f, where: cloudflareServer}
}

// NewFastcom is fast.com's download test (page, script token, API, then one target).
func NewFastcom(f Fetcher) *Engine {
	return &Engine{code: CodeFastcom, f: f, where: fastcomServer}
}

// Code is the engine code.
func (e *Engine) Code() string { return e.code }

// Run finds the server, fetches a probe, then a fetch sized to last about eight seconds,
// capped by the data budget; the rate is the second fetch's.
func (e *Engine) Run(ctx context.Context, req speed.Request) (speed.Result, error) {
	s, err := e.where(ctx, e.f)
	if err != nil {
		return failed(reasonOf(err), 0), nil
	}
	limit := capBytes(req.Budget)
	probe := min(probeBytes, limit)
	c1, err := e.f.Count(ctx, s.host, s.path(probe), probe)
	if err != nil {
		return failed(reasonOf(err), 0), nil
	}
	n := sized(c1, limit-int(c1.Bytes))
	if n < 1 {
		return measured(s, c1, c1), nil
	}
	c2, err := e.f.Count(ctx, s.host, s.path(n), n)
	if err != nil {
		return failed(reasonOf(err), c1.Bytes), nil
	}
	return measured(s, c1, c2), nil
}

// capBytes is MaxBytes within the run's data budget.
func capBytes(b speed.Budget) int {
	if b.Decided && !b.Unlimited && b.MaxBytes < MaxBytes {
		return int(b.MaxBytes) // #nosec G115 -- below MaxBytes (50 MiB)
	}
	return MaxBytes
}

// sized is the second fetch's size: the probe's rate times targetCentis, within left.
func sized(c fetchspool.Counted, left int) int {
	if c.Centis < 1 {
		return min(MaxBytes, left)
	}
	n := c.Bytes * targetCentis / c.Centis
	return int(min(max(n, probeBytes), int64(left)))
}

func measured(s server, c1, c2 fetchspool.Counted) speed.Result {
	res := speed.Result{Usage: speed.Usage{BytesDown: used(c1.Bytes + c2.Bytes)}}
	if c2.Centis < 1 || c2.Bytes < 1 {
		res.Reason = speed.ReasonImpossibleResult
		res.Down = &speed.Outcome{Reason: res.Reason, Phase: "download"}
		return res
	}
	bps := float64(c2.Bytes) * 8 * 100 / float64(c2.Centis)
	one := 1
	res.DownBps, res.Streams = &bps, &one
	res.Down = &speed.Outcome{Measured: true}
	res.ServerName, res.ServerLocation = s.name, s.location
	res.RawJSON = record(s, c2)
	return res
}

// record is the row's raw_json: the server and the precision mark (no client address).
func record(s server, c fetchspool.Counted) []byte {
	b := []byte(`{"precision":`)
	b = strconv.AppendQuote(b, Precision)
	b = append(b, `,"timing":"proc_uptime_cs","server_name":`...)
	b = strconv.AppendQuoteToASCII(b, s.name)
	b = append(b, `,"server_location":`...)
	b = strconv.AppendQuoteToASCII(b, s.location)
	b = append(b, `,"server_host":`...)
	b = strconv.AppendQuoteToASCII(b, s.host)
	b = append(b, `,"bytes":`...)
	b = strconv.AppendInt(b, c.Bytes, 10)
	b = append(b, `,"centis":`...)
	b = strconv.AppendInt(b, c.Centis, 10)
	return append(b, '}')
}

func failed(r speed.Reason, n int64) speed.Result {
	return speed.Result{Reason: r, Down: &speed.Outcome{Reason: r, Phase: "download"},
		Usage: speed.Usage{BytesDown: used(n)}}
}

// used is a byte count as the usage's type (parseCounted refuses a negative count).
func used(n int64) uint64 {
	if n < 0 {
		return 0
	}
	return uint64(n) // #nosec G115 -- not negative
}

// errFormat: an answer of the service this package cannot read.
var errFormat = errors.New("brokered: unexpected answer")

func reasonOf(err error) speed.Reason {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, fetchspool.ErrStopped):
		return speed.ReasonCancelled
	case errors.Is(err, fetchspool.ErrMemory):
		return speed.ReasonMemoryLow
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, fetchspool.ErrLate), errors.Is(err, fetchspool.ErrNoAns):
		return speed.ReasonTimeout
	case errors.Is(err, fetchspool.ErrRefused), errors.Is(err, fetchspool.ErrRequest):
		return speed.ReasonPlanRefused
	case errors.Is(err, errFormat):
		return speed.ReasonProtocolError
	}
	return speed.ReasonServerUnreachable
}
