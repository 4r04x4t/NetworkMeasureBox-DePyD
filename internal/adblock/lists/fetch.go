//go:build !router

// Package lists downloads and reads the block lists (brief N-12 4.6): HTTPS only with the
// certificate always checked, the own user agent, conditional requests, bounded size and time,
// at most 3 redirects and only to HTTPS, never to a loopback, link-local or own address, and a
// refusal (403, 429, Retry-After) stops the list instead of being worked around.
package lists

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"syscall"
	"time"
)

// Bounds (brief N-12 4.6).
const (
	MaxBody      = 32 << 20
	FetchTime    = 120 * time.Second
	maxRedirects = 3
	refuseHold   = time.Hour
)

// Outcome codes.
const (
	CodeOK        = "ok"
	CodeUnchanged = "unchanged"
	CodeRefused   = "refused"
	CodeFailed    = "failed"
	CodeTooLarge  = "too_large"
)

// Result is one fetch.
type Result struct {
	Code         string
	Body         []byte
	ETag         string
	LastModified string
	RetryAfter   time.Time // with CodeRefused
}

// Fetcher downloads lists.
type Fetcher struct {
	Agent  string              // "NetworkMeasureBox/<version> (adblock)"
	Own    func() []netip.Addr // the box's addresses, refused as a target
	Client *http.Client        // nil: NewClient
	Now    func() time.Time    // wall time, for Retry-After
}

// NewClient is the HTTP client of the list downloads: verified TLS 1.2+, no proxy from the
// environment, a dialer that refuses own, loopback and link-local addresses.
func NewClient(own func() []netip.Addr) *http.Client {
	d := &net.Dialer{Timeout: 15 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return err
		}
		return refusedTarget(ap.Addr(), own)
	}}
	tr := &http.Transport{DialContext: d.DialContext, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
		ForceAttemptHTTP2: true, MaxResponseHeaderBytes: 64 << 10, TLSHandshakeTimeout: 15 * time.Second}
	return &http.Client{Transport: tr, Timeout: FetchTime, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return errors.New("lists: too many redirects")
		}
		if req.URL.Scheme != "https" {
			return errors.New("lists: redirect away from https")
		}
		return nil
	}}
}

func refusedTarget(a netip.Addr, own func() []netip.Addr) error {
	a = a.Unmap()
	if a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsUnspecified() || a.IsMulticast() {
		return fmt.Errorf("lists: address %v refused", a)
	}
	if own != nil {
		for _, o := range own() {
			if o == a {
				return fmt.Errorf("lists: own address %v refused", a)
			}
		}
	}
	return nil
}

// Fetch downloads url (https only) with the validators of the last good copy.
func (f *Fetcher) Fetch(ctx context.Context, url, etag, lastMod string) Result {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil || req.URL.Scheme != "https" || req.URL.User != nil {
		return Result{Code: CodeFailed}
	}
	req.Header.Set("User-Agent", f.Agent)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if lastMod != "" {
		req.Header.Set("If-Modified-Since", lastMod)
	}
	c := f.Client
	if c == nil {
		c = NewClient(f.Own)
	}
	resp, err := c.Do(req)
	if err != nil {
		return Result{Code: CodeFailed}
	}
	defer func() { _ = resp.Body.Close() }()
	return f.read(resp)
}

func (f *Fetcher) read(resp *http.Response) Result {
	switch {
	case resp.StatusCode == http.StatusNotModified:
		return Result{Code: CodeUnchanged}
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "":
		return Result{Code: CodeRefused, RetryAfter: f.retryAfter(resp.Header.Get("Retry-After"))}
	case resp.StatusCode != http.StatusOK:
		return Result{Code: CodeFailed}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	switch {
	case err != nil:
		return Result{Code: CodeFailed}
	case len(b) > MaxBody:
		return Result{Code: CodeTooLarge}
	}
	return Result{Code: CodeOK, Body: b, ETag: resp.Header.Get("ETag"), LastModified: resp.Header.Get("Last-Modified")}
}

// retryAfter reads seconds or an HTTP date; at least an hour when absent or shorter.
func (f *Fetcher) retryAfter(v string) time.Time {
	now := f.Now()
	until := now.Add(refuseHold)
	if s, err := strconv.Atoi(v); err == nil && s > 0 {
		until = now.Add(max(time.Duration(min(s, 30*86400))*time.Second, refuseHold))
	} else if t, err := http.ParseTime(v); err == nil && t.After(until) {
		until = t
	}
	return until
}
