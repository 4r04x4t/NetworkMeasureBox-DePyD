//go:build !router

package adblock

import (
	"encoding/json"
	"net/netip"
	"strings"

	"nmb/internal/web/server"
)

// Package ADB-LISTS: the owner's patterns and the blocker's query log. The query log is the
// owner's browsing: it is read on the owner's page only, never written by nmbd, and the audit of
// its switch keeps on/off only. This side checks the blocker's answer again: a name, a type, a
// reason or a client that does not parse never reaches the page.

// Bounds of what the page gets and sends.
const (
	maxLogRows  = 100 // the blocker's LogShown
	maxFilter   = 64
	maxPatterns = 64  // the blocker's match.MaxRegex per kind
	maxPattern  = 150 // the blocker's match.MaxRegexLen
	patternSet  = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-_^$*+?()[]{}|\\,:"
)

// LogEntry is one query as the page shows it.
type LogEntry struct {
	Time    int64  `json:"ts"`
	Client  string `json:"client"` // "" when unknown
	Name    string `json:"name"`
	Type    string `json:"type"`
	Blocked bool   `json:"blocked"`
	Why     string `json:"why"`
}

// LogFilter is a query log request: an exact client address and a part of the name.
type LogFilter struct{ Client, Name string }

func (a *Area) serveQueryLog(r *server.Request) server.Answer {
	if a.d.QueryLog == nil {
		return unavailable()
	}
	client := r.Query.Str("client")
	if client != "" {
		ad, err := netip.ParseAddr(client)
		if err != nil || ad.Zone() != "" {
			return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "not an address", Issues: []server.Issue{{Field: "client", Code: "invalid"}}}}
		}
		client = ad.String()
	}
	raw, err := a.d.QueryLog(r.Ctx, LogFilter{Client: client, Name: strings.ToLower(r.Query.Str("q"))})
	var in []LogEntry
	if err != nil || json.Unmarshal(raw, &in) != nil {
		return unavailable()
	}
	return server.Answer{Body: map[string][]LogEntry{"queries": logRows(in)}}
}

// logRows keeps the entries that pass the page's grammar, at most maxLogRows.
func logRows(in []LogEntry) []LogEntry {
	out := []LogEntry{}
	for _, e := range in {
		if len(out) < maxLogRows && e.Time > 0 && nameKey(e.Name) && typeWord(e.Type) && word(e.Why) && e.Why != "" && clientOK(e.Client) {
			out = append(out, e)
		}
	}
	return out
}

func clientOK(s string) bool {
	if s == "" {
		return true
	}
	a, err := netip.ParseAddr(s)
	return err == nil && a.String() == s
}

// typeWord is a DNS type mnemonic: upper case letters and digits, 1..16.
func typeWord(s string) bool {
	return s != "" && len(s) <= 16 && strings.Trim(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789") == ""
}

// patterns keeps the blocker's patterns to the pattern alphabet and bounds.
func patterns(in []string) []string {
	out := []string{}
	for _, p := range in {
		if len(out) < maxPatterns && p != "" && len(p) <= maxPattern && strings.Trim(p, patternSet) == "" {
			out = append(out, p)
		}
	}
	return out
}

// serveLogSwitch switches the query log; off also empties it.
func (a *Area) serveLogSwitch(r *server.Request) server.Answer {
	on := r.Body.Bool("enabled")
	return a.do(r, Action{Verb: "querylog.set", Enabled: &on}, "enabled", RouteLogSet, onOff(on))
}

func unavailable() server.Answer {
	return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the DNS blocker does not answer"}}
}
