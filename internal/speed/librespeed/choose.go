package librespeed

import (
	"context"
	"errors"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"nmb/internal/speed"
	"nmb/internal/speed/plainhttp"
)

// Choice bounds (brief M-17 3.3; Python probe_iperf_server: TCP connect time, lowest wins).
// Every server of the list up to maxCandidates is probed (SPEED-TUNE: the first 8 of the
// alphabetical public list left out Frankfurt and Prague, and a far server was chosen), 16 at a
// time, so the probes still take at most two probeTimeout rounds within ChoiceBound.
const (
	maxCandidates  = 32
	probeParallel  = 16
	probeTimeout   = 3 * time.Second
	maxChoiceTries = 3
)

// choice is the chosen server and its scheme.
type choice struct {
	srv   Server
	https bool
	peer  string
	tls   string
}

// probe is one candidate's connect time; ok false when it did not connect.
type probe struct {
	srv Server
	d   time.Duration
	ok  bool
}

// choose probes the first candidates' TCP connect time, then checks them in order of that time
// with one GET of the ping URL; the first that answers 2xx is chosen.
func (r *run) choose(ctx context.Context, servers []Server) (choice, error) {
	probes := r.probeAll(ctx, servers[:min(len(servers), maxCandidates)])
	last := fail(speed.ReasonServerUnreachable, errors.New("no candidate connected"))
	tries := 0
	for _, p := range probes {
		if !p.ok || tries >= maxChoiceTries {
			continue
		}
		tries++
		https, _ := r.e.scheme(p.srv)
		ch, err := r.check(ctx, p.srv, https)
		if err == nil {
			return ch, nil
		}
		r.rec.Dropped = append(r.rec.Dropped, string(reasonOf(err)))
		last = err
		if ctx.Err() != nil {
			break
		}
	}
	return choice{}, last
}

// probeAll measures the connect time of each candidate, probeParallel at a time, and sorts them
// by it (stable: list order on ties); failures last.
func (r *run) probeAll(ctx context.Context, cands []Server) []probe {
	out := make([]probe, len(cands))
	sem := make(chan struct{}, probeParallel)
	var wg sync.WaitGroup
	for i, s := range cands {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			out[i] = r.probe(ctx, s)
		}()
	}
	wg.Wait()
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].ok != out[b].ok {
			return out[a].ok
		}
		return out[a].d < out[b].d
	})
	for _, p := range out {
		r.rec.Candidates = append(r.rec.Candidates, candRecord{ID: p.srv.ID, OK: p.ok, ConnectMs: ms(p.d)})
	}
	return out
}

// probe connects twice within probeTimeout and keeps the shorter time: the first connect of a
// name carries a cold name lookup (measured: 170-1600 ms against 16-52 ms warm), which ranked
// servers by their DNS instead of their distance. A failed second connect keeps the first.
func (r *run) probe(ctx context.Context, s Server) probe {
	https, _ := r.e.scheme(s)
	_, addr := s.hostHeader(https)
	pctx, cancel := r.req.Clock.WithTimeout(ctx, probeTimeout)
	defer cancel()
	out := probe{srv: s}
	for range 2 {
		start := r.req.Clock.Mono()
		c, err := r.req.Dial(pctx, "tcp", addr)
		if err != nil {
			return out
		}
		d := r.req.Clock.Mono().Sub(start)
		_ = c.Close()
		if !out.ok || d < out.d {
			out.d, out.ok = d, true
		}
	}
	return out
}

// check GETs the ping URL once. A redirect from http to https on the same host and port is
// tried once with https (an upgrade); every other redirect drops the server.
func (r *run) check(ctx context.Context, s Server, https bool) (choice, error) {
	ch, err := r.checkOnce(ctx, s, https)
	var re *redirectError
	if err == nil || !errors.As(err, &re) {
		return ch, err
	}
	if !https && tlsAvailable && upgrade(s, re.location) {
		return r.checkOnce(ctx, s, true)
	}
	return choice{}, err
}

func (r *run) checkOnce(ctx context.Context, s Server, https bool) (choice, error) {
	c, err := r.e.dial(ctx, r.req, s, https)
	if err != nil {
		return choice{}, err
	}
	defer c.close()
	if _, err := r.pingOnce(ctx, c, s); err != nil {
		return choice{}, err
	}
	return choice{srv: s, https: https, peer: c.peer, tls: c.tlsVer}, nil
}

// upgrade says whether location is the https form of s on the same host (and default or same
// port): the one redirect the engine follows, and only during the choice.
func upgrade(s Server, location string) bool {
	u, err := url.Parse(location)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return false
	}
	if !strings.EqualFold(u.Hostname(), s.Host) {
		return false
	}
	return u.Port() == "" || u.Port() == "443"
}

// pingOnce sends one GET of the ping URL on c and reads its answer; it returns the time from
// the request to the response head.
func (r *run) pingOnce(ctx context.Context, c *hconn, s Server) (time.Duration, error) {
	q, err := r.query()
	if err != nil {
		return 0, err
	}
	pctx, cancel := r.req.Clock.WithTimeout(ctx, pingTimeout)
	defer cancel()
	start := r.req.Clock.Mono()
	if err := c.send("GET", s.target(s.Ping)+"?r="+q, 0); err != nil {
		return 0, err
	}
	h, err := c.head(pctx)
	if err != nil {
		return 0, err
	}
	d := r.req.Clock.Mono().Sub(start)
	return d, r.drain(c, h, 4<<10)
}

// drain reads a small body (ping and upload answers) up to limit bytes, counted as download.
func (r *run) drain(c *hconn, h plainhttp.Head, limit int64) error {
	if h.ContentLength == 0 || h.Status == 204 || h.Status == 304 {
		return nil
	}
	if h.ContentLength < 0 && !h.Chunked {
		return fail(speed.ReasonProtocolError, errors.New("small answer without a length"))
	}
	var buf [512]byte
	body := plainhttp.NewBody(c.br, h, plainhttp.DefaultLimits())
	var total int64
	for {
		n, err := body.Read(buf[:])
		total += int64(n)
		r.account(n, true)
		if total > limit {
			return fail(speed.ReasonProtocolError, errors.New("answer too long"))
		}
		if err != nil {
			return eofOK(err)
		}
	}
}

// query is a random cache-busting value (worker "r=").
func (r *run) query() (string, error) {
	var b [8]byte
	if err := r.e.deps.Random(b[:]); err != nil {
		return "", fail(speed.ReasonProtocolError, err)
	}
	const hex = "0123456789abcdef"
	out := make([]byte, 0, 16)
	for _, x := range b {
		out = append(out, hex[x>>4], hex[x&15])
	}
	return string(out), nil
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
