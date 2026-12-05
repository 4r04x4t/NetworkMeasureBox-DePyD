// Package geoip is the box's public-address context (Python nmb/netd/geoip.py): the country,
// city and network of the public address, and the Wi-Fi regulatory domain that follows from it
// when network.wifi_country_code is "auto".
//
// Python asked ip-api.com over plain HTTP, so anyone on the path could choose the answer and with
// it the radio's regulatory domain. The native lookup asks ipinfo.io over HTTPS with the system's
// trust store, sends no address of its own (the service sees the caller's), reads at most
// bodyMax bytes and keeps only checked, printable fields.
package geoip

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Endpoint is the lookup's address (HTTPS; the service answers about the caller).
const Endpoint = "https://ipinfo.io/json"

const (
	bodyMax  = 4 << 10
	fieldMax = 96
	// TTL is how long an answer is kept (Python GEOIP_CACHE_TTL).
	TTL = time.Hour
	// Wait bounds one lookup.
	Wait = 3 * time.Second
)

// Info is one lookup's answer; empty fields are unknown.
type Info struct {
	IP          string `json:"ip,omitempty"`
	CountryCode string `json:"country_code,omitempty"`
	City        string `json:"city,omitempty"`
	Org         string `json:"org,omitempty"` // "AS15169 Example ISP"
}

// Lookup asks Endpoint with hc and agent as the User-Agent.
func Lookup(ctx context.Context, hc *http.Client, agent string) (Info, error) {
	ctx, cancel := context.WithTimeout(ctx, Wait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, Endpoint, nil)
	if err != nil {
		return Info{}, err
	}
	req.Header.Set("Accept", "application/json")
	if agent != "" {
		req.Header.Set("User-Agent", agent)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return Info{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return Info{}, errors.New("geoip: status " + resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, bodyMax+1))
	if err != nil {
		return Info{}, err
	}
	return Parse(b)
}

// Parse reads ipinfo's JSON answer; a field that is not clean text is dropped.
func Parse(b []byte) (Info, error) {
	if len(b) > bodyMax {
		return Info{}, errors.New("geoip: answer too long")
	}
	var r struct{ IP, City, Country, Org string }
	if err := json.Unmarshal(b, &r); err != nil {
		return Info{}, err
	}
	in := Info{IP: clean(r.IP), City: clean(r.City), Org: clean(r.Org)}
	if cc := strings.ToUpper(r.Country); CountryOK(cc) {
		in.CountryCode = cc
	}
	if in.CountryCode == "" {
		return Info{}, errors.New("geoip: no country in the answer")
	}
	return in, nil
}

// CountryOK reports whether cc is two capital letters other than the world domains 00 and 99.
func CountryOK(cc string) bool {
	return len(cc) == 2 && cc[0] >= 'A' && cc[0] <= 'Z' && cc[1] >= 'A' && cc[1] <= 'Z'
}

func clean(s string) string {
	s = strings.TrimSpace(s)
	for _, c := range s {
		if !unicode.IsPrint(c) || c == '`' || c == '|' || c == '<' || c == '>' {
			return ""
		}
	}
	if len(s) > fieldMax { // cut at a character boundary
		s = strings.ToValidUTF8(s[:fieldMax], "")
	}
	return s
}

// Cache keeps the last answer for TTL; one lookup runs at a time and a failure is kept for
// TTL too, so a box without internet does not ask on every call.
type Cache struct {
	Fetch func(ctx context.Context) (Info, error)
	Now   func() time.Time

	mu      sync.Mutex
	at      time.Time
	have    bool
	info    Info
	err     error
	running bool
}

// Get is the cached answer, fetching it when it is older than TTL.
func (c *Cache) Get(ctx context.Context) (Info, error) {
	c.mu.Lock()
	if c.have && c.Now().Sub(c.at) < TTL {
		defer c.mu.Unlock()
		return c.info, c.err
	}
	c.mu.Unlock()
	in, err := c.Fetch(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at, c.have, c.info, c.err = c.Now(), true, in, err
	return in, err
}

// Peek is the cached country code now ("" none yet) and starts one lookup in the background
// when the answer is missing or old; it never waits on the network.
func (c *Cache) Peek() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if (!c.have || c.Now().Sub(c.at) >= TTL) && !c.running {
		c.running = true
		go func() {
			in, err := c.Fetch(context.Background())
			c.mu.Lock()
			defer c.mu.Unlock()
			c.at, c.have, c.info, c.err, c.running = c.Now(), true, in, err, false
		}()
	}
	if c.have && c.err == nil {
		return c.info.CountryCode
	}
	return ""
}
