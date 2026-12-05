//go:build !router

package ookla

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"net/netip"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Value limits (brief 4.5, 4.6; † values of the brief).
const (
	maxBps      = 100_000_000_000 // 100 Gbit/s
	maxPingMs   = 60_000
	textMax     = 256
	ispMax      = 128
	urlMax      = 2048
	resultURL   = "https://www.speedtest.net/result/"
	maxElapsed  = 3_600_000 // ms; a direction longer than an hour is no measurement
	maxBytesDir = 1 << 50
)

var errBadOutput = errors.New("ookla: not one valid result object")

// The program's result (S-06 OUTPUT, S-07), only the members NMB reads.
type rawResult struct {
	Type       string          `json:"type"`
	Timestamp  string          `json:"timestamp"`
	Ping       *rawPing        `json:"ping"`
	Download   *rawDir         `json:"download"`
	Upload     *rawDir         `json:"upload"`
	PacketLoss *float64        `json:"packetLoss"`
	ISP        string          `json:"isp"`
	Interface  rawIface        `json:"interface"`
	Server     json.RawMessage `json:"server"`
	Result     *rawLink        `json:"result"`
}

type rawPing struct {
	Jitter  *float64 `json:"jitter"`
	Latency *float64 `json:"latency"`
	Low     *float64 `json:"low"`
	High    *float64 `json:"high"`
}

type rawDir struct {
	Bandwidth *float64        `json:"bandwidth"` // bytes per second
	Bytes     *float64        `json:"bytes"`
	Elapsed   *float64        `json:"elapsed"`
	Latency   json.RawMessage `json:"latency"` // an object with iqm, or a bare number (Python)
}

type rawIface struct {
	Name       string `json:"name"`
	InternalIP string `json:"internalIp"`
	ExternalIP string `json:"externalIp"`
	IsVPN      *bool  `json:"isVpn"`
}

type rawServer struct {
	ID       *int64 `json:"id"`
	Host     string `json:"host"`
	Port     *int64 `json:"port"`
	Name     string `json:"name"`
	Location string `json:"location"`
	Country  string `json:"country"`
	IP       string `json:"ip"`
}

type rawLink struct {
	ID        string `json:"id"`
	URL       string `json:"url"`
	Persisted bool   `json:"persisted"`
}

// direction is one validated direction.
type direction struct {
	bps      int64
	bytes    uint64
	elapsed  *int64
	loadedMs *float64
}

// parsed is a validated result: a direction is nil when absent or invalid (REQ-CT-0004).
type parsed struct {
	raw      rawResult
	server   rawServer
	down, up *direction
	byteDown uint64 // the bytes each direction moved, kept even when its figure is invalid
	byteUp   uint64
	pingUs   *int64
	jitterUs *int64
	lossPct  *float64
}

// parseResult reads stdout: JSON lines, the program's log lines allowed, exactly one object of
// type "result" naming at most one server (4.3).
func parseResult(stdout []byte) (*parsed, error) {
	var found []byte
	for _, line := range bytes.Split(stdout, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var head struct {
			Type    string          `json:"type"`
			Servers json.RawMessage `json:"servers"`
		}
		if json.Unmarshal(line, &head) != nil {
			return nil, errBadOutput
		}
		switch {
		case head.Type == "log":
			continue
		case head.Type != "result" || found != nil || head.Servers != nil:
			return nil, errBadOutput
		}
		found = line
	}
	if found == nil {
		return nil, errBadOutput
	}
	return validate(found)
}

func validate(line []byte) (*parsed, error) {
	p := &parsed{}
	if err := json.Unmarshal(line, &p.raw); err != nil {
		return nil, errBadOutput
	}
	if len(p.raw.Server) > 0 && string(p.raw.Server) != "null" {
		if p.raw.Server[0] != '{' || json.Unmarshal(p.raw.Server, &p.server) != nil {
			return nil, errBadOutput
		}
	}
	p.down, p.byteDown = dirOf(p.raw.Download)
	p.up, p.byteUp = dirOf(p.raw.Upload)
	if pg := p.raw.Ping; pg != nil {
		p.pingUs, p.jitterUs = pingOf(pg)
	}
	if l := p.raw.PacketLoss; l != nil && *l >= 0 && *l <= 100 {
		v := *l
		p.lossPct = &v
	}
	return p, nil
}

// pingOf is the latency (above 0) and jitter (0 or more) in microseconds, each within maxPingMs.
func pingOf(pg *rawPing) (ping, jitter *int64) {
	if pg.Latency != nil && *pg.Latency > 0 && *pg.Latency <= maxPingMs {
		v := int64(math.Round(*pg.Latency * 1000))
		ping = &v
	}
	if pg.Jitter != nil && *pg.Jitter >= 0 && *pg.Jitter <= maxPingMs {
		v := int64(math.Round(*pg.Jitter * 1000)) // a measured 0 stays 0
		jitter = &v
	}
	return ping, jitter
}

// dirOf validates one direction: bandwidth B/s × 8 within 1 bit/s .. 100 Gbit/s, else nil.
// The bytes are returned apart: data moved is counted even when the figure is invalid.
func dirOf(d *rawDir) (*direction, uint64) {
	if d == nil {
		return nil, 0
	}
	var n uint64
	if d.Bytes != nil && *d.Bytes >= 0 && *d.Bytes <= maxBytesDir && *d.Bytes == math.Trunc(*d.Bytes) {
		n = uint64(*d.Bytes)
	}
	if d.Bandwidth == nil || *d.Bandwidth != math.Trunc(*d.Bandwidth) {
		return nil, n
	}
	bps := *d.Bandwidth * 8
	if bps < 1 || bps > maxBps {
		return nil, n
	}
	out := &direction{bps: int64(bps), bytes: n, loadedMs: loadedOf(d.Latency)}
	if d.Elapsed != nil && *d.Elapsed >= 0 && *d.Elapsed <= maxElapsed {
		v := int64(*d.Elapsed)
		out.elapsed = &v
	}
	return out, n
}

// loadedOf: latency.iqm (ms), or a bare number as Python accepted; absent → nil.
func loadedOf(raw json.RawMessage) *float64 {
	if len(raw) == 0 {
		return nil
	}
	var v *float64
	if raw[0] == '{' {
		var o struct {
			IQM *float64 `json:"iqm"`
		}
		if json.Unmarshal(raw, &o) != nil {
			return nil
		}
		v = o.IQM
	} else if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	if v == nil || *v <= 0 || *v > maxPingMs {
		return nil
	}
	return v
}

// cleanText: a bounded single-line text, or "" when absent, too long or not plain (F-04b ≤ 256,
// control characters refused).
func cleanText(s string, max int) string {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > max || !utf8.ValidString(s) {
		return ""
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return ""
		}
	}
	return s
}

// serverHost: host:port only with a host; a port without a host gives none (NF-M10-19).
func serverHost(s rawServer) string {
	h := cleanText(s.Host, textMax)
	if h == "" {
		return ""
	}
	if s.Port != nil && *s.Port > 0 && *s.Port <= 65535 && !strings.Contains(h, ":") {
		return h + ":" + strconv.FormatInt(*s.Port, 10)
	}
	return h
}

// serverLocation: "location, country", or the part present; "" when both absent.
func serverLocation(s rawServer) string {
	l, c := cleanText(s.Location, textMax), cleanText(s.Country, textMax)
	switch {
	case l != "" && c != "":
		return cleanText(l+", "+c, textMax)
	case l != "":
		return l
	}
	return c
}

// linkOf: the result link only when Ookla kept the result and the URL is its result page.
func linkOf(r *rawLink) string {
	if r == nil || !r.Persisted || len(r.URL) > urlMax || !strings.HasPrefix(r.URL, resultURL) {
		return ""
	}
	return cleanText(r.URL, urlMax)
}

// globalAddr: an address the runner may store as the public one (M10-L4), else "".
func globalAddr(s string) string {
	a, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil || a.Zone() != "" || !a.IsGlobalUnicast() || a.IsPrivate() {
		return ""
	}
	return a.Unmap().String()
}
