// Package portal is the captive portal support of a Wi-Fi uplink (package GAPS-6 item 6, roadmap
// 6B.6): the check whether a link is behind a portal (an HTTP request that must answer 204, on
// that link only, and the Captive Portal API of RFC 8908 when DHCP option 114 of RFC 8910 names
// one), the reading of a portal page into its terms and forms, the terms fingerprint, and the
// decision whether a saved login may be sent again by itself. It never fills in a form the user
// has not sent once by hand, never one that asks for payment or proof of a person.
package portal

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"time"
)

// The states of a link.
const (
	StateOpen    = "open"    // the check answered 204: the internet is reachable
	StatePortal  = "portal"  // a portal holds the link (a redirect, a page, or the API says so)
	StateOffline = "offline" // the check got no answer at all
)

// CheckURL answers 204 with no body when nothing stands between the box and the internet. Plain
// HTTP on purpose: a portal can only intercept what it can read.
const CheckURL = "http://connectivitycheck.gstatic.com/generate_204"

// Limits of one check.
const (
	CheckWait = 10 * time.Second
	apiMax    = 16 << 10
	drainMax  = 64 << 10
)

// Result is one check of one link.
type Result struct {
	Link  string `json:"link"`
	State string `json:"state"`
	// URL is where the user logs in: the API's user-portal-url, the redirect's target, or the
	// check address itself when the portal answered it with its own page.
	URL         string `json:"portal_url,omitempty"`
	API         bool   `json:"api,omitempty"`
	SecondsLeft int64  `json:"seconds_remaining,omitempty"`
	At          int64  `json:"ts"`
}

// Doer sends one request; the checks' client never follows a redirect and is pinned to the link.
type Doer interface {
	Do(*http.Request) (*http.Response, error)
}

// Check tells the state of the link c is pinned to. apiURI is option 114 ("" when none).
func Check(ctx context.Context, c Doer, apiURI string, now time.Time) Result {
	r := Result{At: now.UnixMilli()}
	if apiURI != "" {
		if captive, u, left, ok := askAPI(ctx, c, apiURI); ok && captive {
			r.State, r.URL, r.API, r.SecondsLeft = StatePortal, u, true, left
			return r
		} else if ok {
			r.SecondsLeft = left
		}
	}
	r.State, r.URL = probe204(ctx, c)
	return r
}

func probe204(ctx context.Context, c Doer) (string, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, CheckURL, nil)
	if err != nil {
		return StateOffline, ""
	}
	resp, err := c.Do(req)
	if err != nil {
		return StateOffline, ""
	}
	defer func() { _ = resp.Body.Close() }()
	n, _ := io.Copy(io.Discard, io.LimitReader(resp.Body, drainMax))
	switch {
	case resp.StatusCode == http.StatusNoContent && n == 0:
		return StateOpen, ""
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		if u, err := resp.Location(); err == nil && WebURL(u) {
			return StatePortal, u.String()
		}
		return StatePortal, ""
	}
	return StatePortal, CheckURL // the portal answered the check itself
}

// askAPI reads the Captive Portal API (RFC 8908 5): only https, only its JSON.
func askAPI(ctx context.Context, c Doer, uri string) (bool, string, int64, bool) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return false, "", 0, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return false, "", 0, false
	}
	req.Header.Set("Accept", "application/captive+json")
	resp, err := c.Do(req)
	if err != nil {
		return false, "", 0, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false, "", 0, false
	}
	var a struct {
		Captive *bool  `json:"captive"`
		Portal  string `json:"user-portal-url"`
		Left    int64  `json:"seconds-remaining"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, apiMax)).Decode(&a) != nil || a.Captive == nil {
		return false, "", 0, false
	}
	pu, err := url.Parse(a.Portal)
	if err != nil || pu.Scheme != "https" || pu.Host == "" {
		a.Portal = "" // RFC 8908 2.1: the portal's URL is https
	}
	return *a.Captive, a.Portal, max(0, a.Left), true
}

// WebURL is an absolute http or https address with a host and no user part.
func WebURL(u *url.URL) bool {
	return u != nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.User == nil
}
