//go:build !router

// Package tailscale is the general build's client of the system tailscaled (package N-15g,
// brief docs/briefs/N-15g.md): its LocalAPI over the Unix socket, read for the status and
// written for a fixed set of changes (running, exit node, advertised routes, accepted routes,
// interactive login, logout). No program is run and no Tailscale code is linked.
package tailscale

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"nmb/internal/clock"
	"syscall"
	"time"
)

// Socket is tailscaled's LocalAPI socket on Linux (its default --socket).
const Socket = "/run/tailscale/tailscaled.sock"

// Bounds (brief N-15g 4).
const (
	ReadTimeout  = 3 * time.Second
	WriteTimeout = 10 * time.Second
	maxStatus    = 4 << 20
	maxSmall     = 256 << 10
	localHost    = "local-tailscaled.sock" // the only Host tailscaled takes without a password
	apiPrefix    = "/localapi/v0/"
)

// Errors of a call; the web area and --status map them to codes.
var (
	ErrNotRunning = errors.New("tailscale: tailscaled is not running (no socket)")
	ErrForbidden  = errors.New("tailscale: tailscaled refused the change (nmbd is not its operator)")
	ErrRefused    = errors.New("tailscale: tailscaled refused the request")
	ErrTooLarge   = errors.New("tailscale: answer larger than the bound")
)

// Client talks to one tailscaled socket.
type Client struct {
	hc  *http.Client
	clk clock.Clock // bounds each call
}

// New is a client of the socket at path (Socket on a device; a test's own socket otherwise).
func New(path string, clk clock.Clock) *Client {
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", path)
	}
	tr := &http.Transport{DialContext: dial, DisableKeepAlives: true, Proxy: nil,
		MaxResponseHeaderBytes: 16 << 10, ResponseHeaderTimeout: WriteTimeout}
	return &Client{hc: &http.Client{Transport: tr, CheckRedirect: noRedirect}, clk: clk}
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// call makes one request and gives the body (at most limit bytes) of a 2xx answer.
func (c *Client) call(ctx context.Context, method, name string, body []byte, timeout time.Duration, limit int64) ([]byte, error) {
	ctx, cancel := c.clk.WithTimeout(ctx, timeout)
	defer cancel()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+localHost+apiPrefix+name, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Sec-Tailscale", "localapi")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
			return nil, ErrNotRunning
		}
		return nil, fmt.Errorf("tailscale: %s %s: %w", method, name, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("tailscale: %s %s: read: %w", method, name, err)
	}
	if int64(len(data)) > limit {
		return nil, ErrTooLarge
	}
	switch {
	case resp.StatusCode == http.StatusForbidden:
		return nil, ErrForbidden
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		// the daemon's text is not passed on: it may name the box's own details
		return nil, fmt.Errorf("%w: %s %s: HTTP %d", ErrRefused, method, name, resp.StatusCode)
	}
	return data, nil
}

// RawStatus is GET status: tailscaled's ipnstate.Status as JSON.
func (c *Client) RawStatus(ctx context.Context) ([]byte, error) {
	return c.call(ctx, http.MethodGet, "status", nil, ReadTimeout, maxStatus)
}

// RawPrefs is GET prefs: tailscaled's ipn.Prefs as JSON.
func (c *Client) RawPrefs(ctx context.Context) ([]byte, error) {
	return c.call(ctx, http.MethodGet, "prefs", nil, ReadTimeout, maxSmall)
}

// patch sends one masked prefs change (built by Change.masked only).
func (c *Client) patch(ctx context.Context, body []byte) error {
	_, err := c.call(ctx, http.MethodPatch, "prefs", body, WriteTimeout, maxSmall)
	return err
}

// LoginInteractive asks the daemon for a login link (it then appears in the status).
func (c *Client) LoginInteractive(ctx context.Context) error {
	_, err := c.call(ctx, http.MethodPost, "login-interactive", nil, WriteTimeout, maxSmall)
	return err
}

// Logout logs the node out of its tailnet.
func (c *Client) Logout(ctx context.Context) error {
	_, err := c.call(ctx, http.MethodPost, "logout", nil, WriteTimeout, maxSmall)
	return err
}
