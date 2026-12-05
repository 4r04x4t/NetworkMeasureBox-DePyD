//go:build !router

// Package client is the collector upload client of the general build (package S-12a, brief
// S-13 section 8 and section 18 row S-12a): it sends the box's speed test rows to the owner's
// collector over protocol 1 (POST /api/ingest), opt-in, HTTPS only, with a bearer token that is a
// secret. It never listens, never polls and never runs a command: share_diagnostics and
// allow_remote_control are refused in this form (events, the report and remote control are
// S-12b/S-12c), so both are always sent false.
//
// One sender owns the cursor. A cursor moves only after a 200 answer with ok true; every other
// answer is a status code, never text, and the next attempt is the next round.
package client

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"strconv"
	"strings"
)

// The settings' limits (spec/config/keys.json collector.*).
const (
	MaxURL      = 300
	MaxToken    = 200
	MaxCaseID   = 80
	MaxPin      = 95 // 64 hex digits, or 32 pairs with colons as nmb-collector fingerprint prints them
	MinInterval = 5
	MaxInterval = 1440
	defInterval = 15
)

// Settings are the collector.* keys the client uses.
type Settings struct {
	Enabled     bool
	URL         string // https://host[:port][/path], no user, query or fragment
	Token       string // printable ASCII, at most MaxToken bytes; a secret
	CaseID      string
	IntervalMin int64
	// Fingerprint pins the collector's certificate (SHA-256, hex, colons allowed): "" verifies
	// the chain and name against the system's roots; set, only that certificate is taken.
	Fingerprint string
	// ShareDiagnostics and AllowRemoteControl are the owner's wishes as set; this form refuses
	// both (never acted on, always sent false). The page shows them as not available.
	ShareDiagnostics   bool
	AllowRemoteControl bool
}

// Defaults are the keys' defaults.
func Defaults() Settings { return Settings{IntervalMin: defInterval} }

// ValidURL checks the form: https, a host, no user information, query or fragment, at most MaxURL bytes.
func ValidURL(s string) bool {
	if s == "" || len(s) > MaxURL || !printable(s) {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.Hostname() != "" && u.User == nil &&
		u.RawQuery == "" && u.Fragment == "" && !u.ForceQuery && u.Opaque == ""
}

// ValidToken checks the form: 1..MaxToken bytes of printable ASCII without space (the server's rule).
func ValidToken(s string) bool {
	return s != "" && len(s) <= MaxToken && printable(s) && !strings.Contains(s, " ")
}

// ValidCaseID checks the form: at most MaxCaseID bytes of printable text without control characters.
func ValidCaseID(s string) bool {
	if len(s) > MaxCaseID {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == 0xfffd {
			return false
		}
	}
	return true
}

func printable(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			if s[i] != ' ' {
				return false
			}
		}
	}
	return true
}

// Ready reports whether an upload can be sent (a valid address and a token, and no pin or a valid one: a
// broken pin stops the upload, it never turns the check off).
func (s Settings) Ready() bool {
	return ValidURL(s.URL) && ValidToken(s.Token) && (s.Fingerprint == "" || ValidFingerprint(s.Fingerprint))
}

// NormalFingerprint is the pin as 64 lowercase hex digits (colons dropped).
func NormalFingerprint(s string) string { return strings.ToLower(strings.ReplaceAll(s, ":", "")) }

// ValidFingerprint checks the form: at most MaxPin bytes; without colons, 64 hex digits; colons, when used,
// between every pair.
func ValidFingerprint(s string) bool {
	if len(s) > MaxPin || (strings.Contains(s, ":") && len(s) != MaxPin) {
		return false
	}
	h := NormalFingerprint(s)
	if len(h) != 64 {
		return false
	}
	for i := 0; i < len(h); i++ {
		if !(h[i] >= '0' && h[i] <= '9' || h[i] >= 'a' && h[i] <= 'f') {
			return false
		}
	}
	return !strings.Contains(s, ":") || colonsBetweenPairs(s)
}

func colonsBetweenPairs(s string) bool {
	for i := 2; i < len(s); i += 3 {
		if s[i] != ':' {
			return false
		}
	}
	return true
}

// Key is the digest of the address and the token: a cursor belongs to one collector and one
// token, and is started again when either changes. The token itself is never stored with it.
func (s Settings) Key() string {
	h := sha256.Sum256([]byte(s.URL + "\n" + s.Token))
	return hex.EncodeToString(h[:])
}

// Endpoint is the ingest address (the URL without a trailing "/", then /api/ingest).
func (s Settings) Endpoint() string { return strings.TrimRight(s.URL, "/") + "/api/ingest" }

// Apply sets every valid value of m (key names without "collector.") over s; an invalid one is
// left out, so a bad line never changes the setting.
func Apply(s Settings, m map[string]string) Settings {
	for k, v := range m {
		if set := applyKey(k); set != nil {
			set(&s, strings.TrimSpace(v))
		}
	}
	return s
}

// applyKey is the setter of key k (nil for an unknown key): it sets a valid value and leaves the
// setting as it is otherwise.
func applyKey(k string) func(*Settings, string) {
	switch k {
	case "enabled", "share_diagnostics", "allow_remote_control":
		return applyFlag(k)
	case "interval_min":
		return func(s *Settings, v string) {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= MinInterval && n <= MaxInterval {
				s.IntervalMin = n
			}
		}
	}
	return applyTextKey(k)
}

// applyTextKey is the setter of a text key (nil for an unknown key).
func applyTextKey(k string) func(*Settings, string) {
	switch k {
	case "url":
		return func(s *Settings, v string) {
			if v == "" || ValidURL(v) {
				s.URL = v
			}
		}
	case "token":
		return func(s *Settings, v string) {
			if v == "" || ValidToken(v) {
				s.Token = v
			}
		}
	case "fingerprint":
		return func(s *Settings, v string) {
			if len(v) <= MaxPin && printable(v) {
				s.Fingerprint = v // kept as given: an invalid one makes Ready false, so nothing is sent
			}
		}
	case "case_id":
		return func(s *Settings, v string) {
			if ValidCaseID(v) {
				s.CaseID = v
			}
		}
	}
	return nil
}

func applyFlag(k string) func(*Settings, string) {
	return func(s *Settings, v string) {
		if v == "true" || v == "false" {
			*s = setFlag(*s, k, v == "true")
		}
	}
}

func setFlag(s Settings, k string, on bool) Settings {
	switch k {
	case "enabled":
		s.Enabled = on
	case "share_diagnostics":
		s.ShareDiagnostics = on
	default:
		s.AllowRemoteControl = on
	}
	return s
}

// Values are s as key = value text (key names without "collector.").
func (s Settings) Values() map[string]string {
	return map[string]string{"enabled": strconv.FormatBool(s.Enabled), "url": s.URL, "token": s.Token, "case_id": s.CaseID,
		"interval_min": strconv.FormatInt(s.IntervalMin, 10), "fingerprint": s.Fingerprint, "share_diagnostics": strconv.FormatBool(s.ShareDiagnostics),
		"allow_remote_control": strconv.FormatBool(s.AllowRemoteControl)}
}
