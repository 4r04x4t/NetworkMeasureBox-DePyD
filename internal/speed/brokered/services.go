package brokered

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"

	"nmb/internal/fetchspool"
)

const (
	cfHost      = "speed.cloudflare.com"
	fastPage    = "fast.com"
	fastAPI     = "api.fast.com"
	fastSuffix  = ".oca.nflxvideo.net"
	traceMax    = 4 << 10
	pageMax     = 128 << 10
	scriptMax   = 512 << 10
	apiMax      = 16 << 10
	textMax     = 64
	tokenMaxLen = 128
)

// cloudflareServer: the edge's data-centre code from /cdn-cgi/trace names the location.
func cloudflareServer(ctx context.Context, f Fetcher) (server, error) {
	b, err := f.Do(ctx, fetchspool.Request{Host: cfHost, Path: "/cdn-cgi/trace", Max: traceMax})
	if err != nil {
		return server{}, err
	}
	colo := ""
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "colo="); ok && alnum(v) && len(v) <= 16 {
			colo = v
		}
	}
	return server{host: cfHost, name: "Cloudflare", location: colo,
		path: func(n int) string { return "/__down?bytes=" + strconv.Itoa(n) }}, nil
}

// fastcomServer follows the page flow: the page names its app script, the script holds the
// public app token, the API gives one target with its city and country.
func fastcomServer(ctx context.Context, f Fetcher) (server, error) {
	page, err := f.Do(ctx, fetchspool.Request{Host: fastPage, Path: "/", Max: pageMax})
	if err != nil {
		return server{}, err
	}
	script, ok := between(page, `src="/app-`, `.js"`)
	if !ok || !alnum(script) {
		return server{}, errFormat
	}
	js, err := f.Do(ctx, fetchspool.Request{Host: fastPage, Path: "/app-" + script + ".js", Max: scriptMax})
	if err != nil {
		return server{}, err
	}
	tok, ok := between(js, `token:"`, `"`)
	if !ok || !alnum(tok) || len(tok) > tokenMaxLen {
		return server{}, errFormat
	}
	api, err := f.Do(ctx, fetchspool.Request{Host: fastAPI,
		Path: "/netflix/speedtest/v2?https=true&token=" + tok + "&urlCount=1", Max: apiMax})
	if err != nil {
		return server{}, err
	}
	return fastTarget(api)
}

// fastTarget is the API answer's first target (no client address is kept).
func fastTarget(api []byte) (server, error) {
	var a struct {
		Targets []struct {
			URL      string `json:"url"`
			Location struct {
				City    string `json:"city"`
				Country string `json:"country"`
			} `json:"location"`
		} `json:"targets"`
	}
	if json.Unmarshal(api, &a) != nil || len(a.Targets) == 0 {
		return server{}, errFormat
	}
	t := a.Targets[0]
	u, err := url.Parse(t.URL)
	if err != nil || u.Scheme != "https" || u.Port() != "" || u.User != nil || !strings.HasSuffix(u.Hostname(), fastSuffix) ||
		u.Path != "/speedtest" || u.Fragment != "" {
		return server{}, errFormat
	}
	host, query := u.Hostname(), u.RawQuery
	loc := clip(t.Location.City)
	if c := clip(t.Location.Country); c != "" {
		loc = strings.TrimPrefix(loc+", "+c, ", ")
	}
	return server{host: host, name: "fast.com (Netflix)", location: loc,
		path: func(n int) string { return "/speedtest/range/0-" + strconv.Itoa(n-1) + "?" + query }}, nil
}

// between is the text after the first open and before the next close. It works on the answer's
// bytes: the fast.com app script is about 130 KB, and a string copy of it doubled what nmbd held
// on the router (RTFIX1).
func between(b []byte, open, close string) (string, bool) {
	_, rest, ok := bytes.Cut(b, []byte(open))
	if !ok {
		return "", false
	}
	v, _, ok := bytes.Cut(rest, []byte(close))
	return string(v), ok && len(v) > 0
}

func alnum(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// clip keeps printable ASCII letters, digits, spaces, dots and dashes, at most textMax bytes.
func clip(s string) string {
	var b strings.Builder
	for i := 0; i < len(s) && b.Len() < textMax; i++ {
		c := s[i]
		if c == ' ' || c == '.' || c == '-' || alnum(string(c)) {
			b.WriteByte(c)
		}
	}
	return strings.TrimSpace(b.String())
}
