package librespeed

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"nmb/internal/speed"
	"nmb/internal/speed/plainhttp"
)

// listTimeout bounds the list fetch inside the run's deadline.
const listTimeout = 10 * time.Second

// List sources for the record.
const (
	sourceBuiltin = "builtin"
	sourceCache   = "cache"
	sourceStale   = "stale_cache"
	sourceFetched = "fetched"
)

// candidates is the merged list (owner's first) narrowed to usable schemes and to the configured
// server, if any.
func (r *run) candidates(ctx context.Context) ([]Server, error) {
	all := merge(r.e.own, r.loadList(ctx))
	var out []Server
	for _, s := range all {
		if _, ok := r.e.scheme(s); ok && r.e.selected(s) {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil, fail(speed.ReasonNotConfigured, errors.New("no usable server"))
	}
	return out, nil
}

// scheme is the scheme a server is used with: https when offered and built in; plain http only
// when the server offers no usable https and declares http, and allow_http is on.
func (e *Engine) scheme(s Server) (https, ok bool) {
	if s.HTTPS && tlsAvailable {
		return true, true
	}
	return false, s.HTTPOK && e.cfg.AllowHTTP
}

// selected says whether s matches librespeed_server (empty: every server).
func (e *Engine) selected(s Server) bool {
	want := strings.ToLower(e.cfg.Server)
	if want == "" {
		return true
	}
	if id, err := strconv.Atoi(want); err == nil {
		return s.ID == id && id > 0
	}
	return s.Host == want
}

// loadList is the cached list when fresh, else a fetched one, else a stale cache up to 30 days,
// else the built-in table. A failure never fails the run. The router build (no TLS) uses the
// built-in table only: the public list is HTTPS (RTPARITY; the fetch and cache code is not linked).
func (r *run) loadList(ctx context.Context) []Server {
	url := r.e.cfg.ListURL
	if url == "" || !tlsAvailable {
		r.rec.ListSource = sourceBuiltin
		return builtin()
	}
	now := r.req.Clock.Wall()
	c, cacheErr := r.readCache()
	fresh, usable := c.age(now)
	if cacheErr == nil && fresh {
		r.rec.ListSource = sourceCache
		return markHTTP(c.servers)
	}
	if list, err := r.fetchList(ctx, url, now); err == nil {
		r.rec.ListSource = sourceFetched
		return list
	}
	r.e.log("list_fetch_failed")
	if cacheErr == nil && usable {
		r.rec.ListSource = sourceStale
		return markHTTP(c.servers)
	}
	r.rec.ListSource = sourceBuiltin
	return builtin()
}

func (r *run) readCache() (cached, error) {
	if r.e.deps.Store == nil {
		return cached{}, errCache
	}
	b, ok := r.e.deps.Store.Load()
	if !ok {
		return cached{}, errCache
	}
	return ParseCache(b)
}

// fetchList fetches the list (and the .well-known fallback for the default URL) and saves it.
func (r *run) fetchList(ctx context.Context, url string, now time.Time) ([]Server, error) {
	body, err := r.fetch(ctx, url)
	if err != nil && url == DefaultListURL {
		url = wellKnownURL
		body, err = r.fetch(ctx, url)
	}
	if err != nil {
		return nil, err
	}
	list, _, err := ParseList(body)
	if err != nil {
		return nil, err
	}
	if r.e.deps.Store != nil {
		if b, err := encodeCache(now, url, body); err == nil && r.e.deps.Store.Save(b) != nil {
			r.e.log("list_cache_save_failed")
		}
	}
	return markHTTP(list), nil
}

// fetch GETs a list URL and returns its body, at most MaxListBytes.
func (r *run) fetch(ctx context.Context, url string) ([]byte, error) {
	src, err := ParseServerURL(url, false)
	if err != nil {
		return nil, err
	}
	https, ok := r.e.scheme(src)
	if !ok {
		return nil, ErrList
	}
	fctx, cancel := r.req.Clock.WithTimeout(ctx, listTimeout)
	defer cancel()
	c, err := r.e.dial(fctx, r.req, src, https)
	if err != nil {
		return nil, err
	}
	defer c.close()
	if err := c.send("GET", src.Base, 0); err != nil {
		return nil, err
	}
	h, err := c.head(fctx)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	n, err := io.Copy(&buf, io.LimitReader(plainhttp.NewBody(c.br, h, plainhttp.DefaultLimits()), MaxListBytes+1))
	r.account(int(n), true)
	if err != nil || n > MaxListBytes {
		return nil, ErrList
	}
	return buf.Bytes(), nil
}

// markHTTP sets the plain-HTTP marks of the built-in table on list entries of the same host and
// port (a list cannot gain plain HTTP for another host by reusing an id).
func markHTTP(list []Server) []Server {
	ok := map[string]bool{}
	for _, s := range builtin() {
		ok[s.key()] = s.HTTPOK
	}
	for i := range list {
		list[i].HTTPOK = list[i].HTTPOK || ok[list[i].key()]
	}
	return list
}
