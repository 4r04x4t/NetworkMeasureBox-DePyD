//go:build !router

// Package iperfpub is the public iPerf3 server list of the general build (package MISCGAPS a;
// Python's nmb/speed/iperf_directory.py): a bundled copy of iperf3serverlist.net's export, a
// TCP connect probe of its servers with bounded parallelism and time, and the lowest-latency
// server for the iPerf3 schedule's "best server" option.
//
// Python fetched the list at run time (24 h cache, no pin, an HTML scrape as fallback). Here
// the list is bundled and never fetched by the box: servers.json is the export as downloaded,
// and its SHA-256 is pinned in SourceSHA256. To refresh it, download SourceURL, put the file in
// place of servers.json and set SourceSHA256 and SourceDate in the same change; the test
// TestBundledPin fails until both agree.
package iperfpub

import (
	_ "embed" // the bundled list
	"encoding/json"
	"errors"
	"net/netip"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The bundled list's source and pin.
const (
	SourceURL    = "https://export.iperf3serverlist.net/listed_iperf3_servers.json"
	SourceSHA256 = "120104e2e9bde05a181c689cd3e8f4498a47a9281869ca989205a3254523d0d8"
	SourceDate   = "2026-12-04"
)

// Limits of one list.
const (
	maxListBytes = 256 << 10
	maxServers   = 1000
	maxHostLen   = 253
	maxTextLen   = 64
)

//go:embed servers.json
var bundled []byte

// Server is one public iPerf3 server: its first port and the list's labels (text, never
// trusted for anything but showing).
type Server struct {
	Host      string `json:"host"`
	Port      uint16 `json:"port"`
	Continent string `json:"continent"`
	Country   string `json:"country"`
	Site      string `json:"site"`
	Provider  string `json:"provider"`
}

// Addr is host:port for a dial.
func (s Server) Addr() string { return joinHostPort(s.Host, s.Port) }

func joinHostPort(host string, port uint16) string {
	if strings.Contains(host, ":") {
		return "[" + host + "]:" + strconv.Itoa(int(port))
	}
	return host + ":" + strconv.Itoa(int(port))
}

// upstream is one row of the export.
type upstream struct {
	Host      string `json:"IP/HOST"`
	Port      string `json:"PORT"`
	Continent string `json:"CONTINENT"`
	Country   string `json:"COUNTRY"`
	Site      string `json:"SITE"`
	Provider  string `json:"PROVIDER"`
}

// ErrList is a list that cannot be read at all.
var ErrList = errors.New("iperfpub: the server list cannot be read")

// Bundled is the bundled list, parsed.
func Bundled() ([]Server, error) { return Parse(bundled) }

// Parse reads an export: rows with a bad host or port are dropped, labels are cut to plain
// text, a host:port is kept once, at most maxServers rows.
func Parse(b []byte) ([]Server, error) {
	if len(b) == 0 || len(b) > maxListBytes {
		return nil, ErrList
	}
	var rows []upstream
	if err := json.Unmarshal(b, &rows); err != nil {
		return nil, ErrList
	}
	out := make([]Server, 0, len(rows))
	seen := map[string]bool{}
	for _, r := range rows {
		s, ok := serverOf(r)
		if !ok || seen[s.Addr()] || len(out) == maxServers {
			continue
		}
		seen[s.Addr()] = true
		out = append(out, s)
	}
	return out, nil
}

func serverOf(r upstream) (Server, bool) {
	host := strings.ToLower(strings.TrimSpace(r.Host))
	port, ok := firstPort(r.Port)
	if !ok || !hostOK(host) {
		return Server{}, false
	}
	return Server{Host: host, Port: port, Continent: label(r.Continent), Country: label(r.Country),
		Site: label(r.Site), Provider: label(r.Provider)}, true
}

// firstPort is the first port of "5201" or "5201-5209".
func firstPort(s string) (uint16, bool) {
	first, _, _ := strings.Cut(strings.TrimSpace(s), "-")
	n, err := strconv.ParseUint(first, 10, 16)
	if err != nil || n == 0 {
		return 0, false
	}
	return uint16(n), true
}

// hostOK: an IP address that is public (global unicast, not private), or a DNS name.
func hostOK(h string) bool {
	if a, err := netip.ParseAddr(h); err == nil {
		return a.IsGlobalUnicast() && !a.IsPrivate() && a.Zone() == ""
	}
	if h == "" || len(h) > maxHostLen || !strings.Contains(h, ".") {
		return false
	}
	for _, l := range strings.Split(h, ".") {
		if !labelOK(l) {
			return false
		}
	}
	return true
}

func labelOK(l string) bool {
	if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
		return false
	}
	for i := range len(l) {
		if c := l[i]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// label keeps printable text, at most maxTextLen runes.
func label(s string) string {
	if !utf8.ValidString(s) {
		return ""
	}
	var b strings.Builder
	n := 0
	for _, r := range strings.TrimSpace(s) {
		if n == maxTextLen {
			break
		}
		if unicode.IsPrint(r) {
			b.WriteRune(r)
			n++
		}
	}
	return b.String()
}
