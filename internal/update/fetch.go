//go:build !router

package update

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Release location (owner decision D2, 2026-12-04): GitHub Releases of the public repository, the
// latest non-prerelease as the stable channel. Redirects go only to these hosts, over HTTPS.
const (
	ReleaseBase  = "https://github.com/4r04x4t/NetworkMeasureBox-DePyD/releases/latest/download/"
	fetchTimeout = 10 * time.Minute
	maxRedirects = 5
)

var allowedHosts = map[string]bool{"github.com": true, "objects.githubusercontent.com": true}

// ErrRedirect means the release host sent the client elsewhere.
var ErrRedirect = errors.New("redirect to a host that is not allowed")

// Getter fetches one URL's body, at most max bytes (more is an error). The real one is HTTPGetter;
// tests count the calls (no fetch without an owner action).
type Getter interface {
	Get(ctx context.Context, u string, max int64, w io.Writer) error
}

// HTTPGetter is the real fetch: HTTPS only, redirects only to the allowed hosts.
type HTTPGetter struct{ Client *http.Client }

// NewHTTPGetter makes the client with the redirect rule; base is the transport (nil: default).
func NewHTTPGetter(base http.RoundTripper) HTTPGetter {
	return HTTPGetter{Client: &http.Client{Transport: base, Timeout: fetchTimeout, CheckRedirect: checkRedirect}}
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects || !allowedURL(req.URL) {
		return ErrRedirect
	}
	return nil
}

func allowedURL(u *url.URL) bool {
	return u.Scheme == "https" && allowedHosts[u.Hostname()] && (u.Port() == "" || u.Port() == "443") && u.User == nil
}

// Get fetches u into w.
func (g HTTPGetter) Get(ctx context.Context, u string, max int64, w io.Writer) error {
	pu, err := url.Parse(u)
	if err != nil || !allowedURL(pu) {
		return ErrRedirect
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "nmbd-update")
	resp, err := g.Client.Do(req)
	if err != nil {
		return fmt.Errorf("fetch: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch: HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > max {
		return ErrFileTooLong
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, max+1))
	if err != nil {
		return fmt.Errorf("fetch: %w", err)
	}
	if n > max {
		return ErrFileTooLong
	}
	return nil
}
