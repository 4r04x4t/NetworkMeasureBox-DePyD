//go:build !router

package rtr

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

// State is the engine's persistent client state of each control service (brief M-08 4.7,
// M08-R3, M08-R10): one flat folder (the daemon's state folder), files named after the service
// id. The daemon's implementation (internal/fulld) reads with O_NOFOLLOW, writes atomically with
// mode 0600 (internal/statefile). Read's ok is false for a file that is absent or refused.
type State interface {
	Read(name string) (data []byte, ok bool)
	Write(name string, data []byte) error
	Remove(name string) error
}

// The state files of one service (brief B10: F-04c names a folder per service; the daemon's
// statefile has no sub-folder creation yet, so the service id is part of the name).
const (
	fileUUID    = ".uuid"
	fileConsent = ".consent.json"
	fileLoop    = ".loop.json"
	filePrefix  = "rmbt-"
	maxStateLen = 4 << 10
	maxHostLen  = 100 // so every state file name stays within the folder's 128-byte names
)

func stateName(service, kind string) string { return filePrefix + service + kind }

// ErrControlURL is a control_url that is not exactly https://<host>[:<port>].
var ErrControlURL = errors.New("rtr: control_url must be https://<host>[:<port>]")

// Service is one control service: the URL's host[:port] for connections and its id for the
// state files (the host, with _<port> for a port other than 443; brief 4.5).
type Service struct {
	ID       string
	Host     string // name for TLS and the Host header
	HostPort string // host:port for the dial
}

// ParseControlURL checks control_url (brief 4.5, 11): https, an RFC 1123 host name in lower
// case, an optional port 1-65535; no path, query, fragment or user info.
func ParseControlURL(u string) (Service, error) {
	rest, ok := strings.CutPrefix(u, "https://")
	if !ok || rest == "" || strings.ContainsAny(rest, "/?#@[] \\") {
		return Service{}, ErrControlURL
	}
	host, port := rest, "443"
	if i := strings.LastIndexByte(rest, ':'); i >= 0 {
		host, port = rest[:i], rest[i+1:]
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 || strconv.Itoa(p) != port {
			return Service{}, ErrControlURL
		}
	}
	if !hostName(host) {
		return Service{}, ErrControlURL
	}
	id := host
	if port != "443" {
		id += "_" + port
	}
	return Service{ID: id, Host: host, HostPort: host + ":" + port}, nil
}

// hostName: lower-case RFC 1123 labels, at least two, no IP literal, at most maxHostLen.
func hostName(h string) bool {
	if len(h) == 0 || len(h) > maxHostLen {
		return false
	}
	labels := strings.Split(h, ".")
	if len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if !label(l) {
			return false
		}
	}
	last := labels[len(labels)-1]
	return strings.Trim(last, "0123456789") != "" // the top label is not numeric: no IPv4 literal
}

func label(l string) bool {
	if len(l) == 0 || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
		return false
	}
	for i := 0; i < len(l); i++ {
		c := l[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// ConsentRecord is a person's acceptance of one service's terms (brief 4.7, D5).
type ConsentRecord struct {
	ServiceID    string `json:"service_id"`
	ControlURL   string `json:"control_url"`
	TermsVersion int64  `json:"terms_version"`
	TermsURL     string `json:"terms_url"`
	AcceptedAt   string `json:"accepted_at"`
}

// Accept stores a person's acceptance of the terms version they were shown (the accept call of
// F-04e, brief B8). Only that call writes it; the engine never accepts for the user (F-M08-01).
func Accept(st State, controlURL string, version int64, termsURL string, at time.Time) error {
	svc, err := ParseControlURL(controlURL)
	if err != nil {
		return err
	}
	if version <= 0 || !httpsURL(termsURL) {
		return errors.New("rtr: terms version or URL not valid")
	}
	b, err := json.Marshal(ConsentRecord{ServiceID: svc.ID, ControlURL: controlURL, TermsVersion: version,
		TermsURL: termsURL, AcceptedAt: at.UTC().Format(time.RFC3339)})
	if err != nil {
		return err
	}
	return st.Write(stateName(svc.ID, fileConsent), b)
}

// Withdraw deletes the service's consent, client UUID and loop series (brief 4.7); the box's
// rows stay.
func Withdraw(st State, controlURL string) error {
	svc, err := ParseControlURL(controlURL)
	if err != nil {
		return err
	}
	var first error
	for _, k := range []string{fileConsent, fileUUID, fileLoop} {
		if err := st.Remove(stateName(svc.ID, k)); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// Consent is the service's stored acceptance; ok false when none or not valid for it.
func Consent(st State, svc Service) (ConsentRecord, bool) {
	var c ConsentRecord
	b, ok := st.Read(stateName(svc.ID, fileConsent))
	if !ok || len(b) > maxStateLen || json.Unmarshal(b, &c) != nil {
		return ConsentRecord{}, false
	}
	return c, c.ServiceID == svc.ID && c.TermsVersion > 0
}

// clientUUID is the service's stored client UUID; "" when none.
func clientUUID(st State, svc Service) string {
	b, ok := st.Read(stateName(svc.ID, fileUUID))
	if !ok {
		return ""
	}
	u := strings.TrimSpace(string(b))
	if !isUUID(u) {
		return ""
	}
	return u
}

// loopState is the series of scheduled runs sent to RTR as loop mode (brief 4.1 step 2).
type loopState struct {
	LoopUUID string `json:"loop_uuid"`
	Counter  int64  `json:"test_counter"`
	MaxDelay int64  `json:"max_delay"`
	Started  int64  `json:"started_ms"`
}

// loopSeriesMax is the longest series (RTR's desktop example LOOP_MODE_MAX_DURATION, 48 h).
const loopSeriesMax = 48 * time.Hour

func readLoop(st State, svc Service) loopState {
	var l loopState
	b, ok := st.Read(stateName(svc.ID, fileLoop))
	if !ok || len(b) > maxStateLen || json.Unmarshal(b, &l) != nil || (l.LoopUUID != "" && !isLoopUUID(l.LoopUUID)) {
		return loopState{}
	}
	return l
}

// next is the series of the next scheduled run: a new one when the interval changed or the
// series is older than 48 h.
func (l loopState) next(maxDelay, nowMs int64) loopState {
	if l.LoopUUID == "" || l.MaxDelay != maxDelay || nowMs-l.Started > loopSeriesMax.Milliseconds() || nowMs < l.Started {
		return loopState{MaxDelay: maxDelay, Started: nowMs, Counter: 1}
	}
	l.Counter++
	return l
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !hex(c) {
				return false
			}
		}
	}
	return true
}

func hex(c byte) bool { return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' }

// isLoopUUID: a UUID with RTR's L prefix.
func isLoopUUID(s string) bool { return len(s) == 37 && s[0] == 'L' && isUUID(s[1:]) }

func httpsURL(s string) bool {
	return strings.HasPrefix(s, "https://") && len(s) <= 512 && printableNoSpace(s)
}

func printableNoSpace(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] >= 0x7f {
			return false
		}
	}
	return true
}
