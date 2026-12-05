//go:build !router

// Package capture is the box's packet capture (package G7b/G7c; Python nmb/sniffer/engine.py and
// /api/sniffer/*). nmbd (no capability) writes a small request file into the capture's own
// folder; nmb-capture.path starts nmb-capture.service, whose only capability is CAP_NET_RAW. The
// helper reads the request as untrusted input, captures on one of the box's own links for at
// most MaxSecs seconds and MaxBytes bytes with an optional filter from a fixed set (no BPF text),
// writes a .pcap and a live status (packets and bytes per protocol) that nmbd reads. nmbd hands
// the file out once and deletes it; a file not fetched is deleted after Keep.
//
// The Python faults not copied: the interface is never taken free from the request (it must be
// one of the box's own links, checked by nmbd and again here), there is no unauthenticated
// route, and nothing is downloaded by a GET.
package capture

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/netip"
	"time"
)

// Limits and actions.
const (
	ActStart  = "start"
	ActStop   = "stop"
	MaxSecs   = 120
	MaxBytes  = 20_000_000 // the .pcap with its headers
	Keep      = time.Hour  // a file not fetched is deleted after this
	WantMax   = 512
	idLen     = 16
	ifnameMax = 15 // IFNAMSIZ-1
)

// Protocols of the filter.
const (
	ProtoTCP  = "tcp"
	ProtoUDP  = "udp"
	ProtoICMP = "icmp"
)

// Want is the request nmbd writes.
type Want struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	Iface  string `json:"iface,omitempty"`
	Secs   int    `json:"secs,omitempty"`
	Host   string `json:"host,omitempty"`
	Port   int    `json:"port,omitempty"`
	Proto  string `json:"proto,omitempty"`
}

// ErrWant is any request that is not exactly the closed form.
var ErrWant = errors.New("capture: request refused")

// ParseWant reads the request strictly: at most WantMax bytes, one object, known members only,
// a 16-hex id, start (a link name, 1..MaxSecs seconds, a valid filter) or stop (nothing else).
func ParseWant(b []byte) (Want, error) {
	if len(b) > WantMax {
		return Want{}, ErrWant
	}
	d := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(b)))
	d.DisallowUnknownFields()
	var w Want
	if d.Decode(&w) != nil || d.More() || !IDOK(w.ID) {
		return Want{}, ErrWant
	}
	switch w.Action {
	case ActStop:
		if w != (Want{ID: w.ID, Action: ActStop}) {
			return Want{}, ErrWant
		}
	case ActStart:
		if !IfnameOK(w.Iface) || w.Secs < 1 || w.Secs > MaxSecs {
			return Want{}, ErrWant
		}
		if _, err := w.Filter(); err != nil {
			return Want{}, ErrWant
		}
	default:
		return Want{}, ErrWant
	}
	return w, nil
}

// Filter is the request's filter.
func (w Want) Filter() (Filter, error) { return NewFilter(w.Host, w.Port, w.Proto) }

// IDOK reports 16 lower-case hex digits.
func IDOK(id string) bool {
	if len(id) != idLen {
		return false
	}
	for i := range len(id) {
		if c := id[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// IfnameOK checks the form: a plausible link name (letters, digits, '.', '_', '-'; 1..15). Whether it is one of
// the box's own links is checked against the kernel's list, by nmbd and by the helper.
func IfnameOK(s string) bool {
	if len(s) == 0 || len(s) > ifnameMax || s == "." || s == ".." {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// Filter is the fixed filter: a host address (source or destination), a port (source or
// destination; TCP or UDP) and a protocol. A zero member does not filter.
type Filter struct {
	Host  netip.Addr
	Port  uint16
	Proto string
}

// NewFilter checks the filter's members: an address in canonical form, a port 1..65535 (none
// with icmp), a protocol of the fixed set.
func NewFilter(host string, port int, proto string) (Filter, error) {
	var f Filter
	if host != "" {
		a, err := netip.ParseAddr(host)
		if err != nil || a.Zone() != "" || a.String() != host {
			return Filter{}, ErrWant
		}
		f.Host = a.Unmap()
	}
	switch proto {
	case "", ProtoTCP, ProtoUDP, ProtoICMP:
		f.Proto = proto
	default:
		return Filter{}, ErrWant
	}
	if port < 0 || port > 65535 || port > 0 && proto == ProtoICMP {
		return Filter{}, ErrWant
	}
	f.Port = uint16(port)
	return f, nil
}

// Empty reports whether the filter takes every packet.
func (f Filter) Empty() bool { return f == Filter{} }
