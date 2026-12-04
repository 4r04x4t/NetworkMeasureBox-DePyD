//go:build !router

package adblock

import (
	"encoding/json"
	"strings"

	"nmb/internal/web/server"
)

// Package G4b: the blocker's query statistics as the owner's page shows them: the top names
// asked and blocked, the queries and blocked share per hour of the last day, and the busiest
// clients as hashes only. This side checks the blocker's answer again: a name that is not a DNS
// name and a client key that is not a hash never reach the page.

// Bounds of what the page gets.
const (
	maxRows    = 50
	maxHours   = 24
	clientHash = 16 // hex digits of the blocker's client HMAC
)

// Entry is one row of a top table.
type Entry struct {
	Key   string `json:"key"`
	Count uint64 `json:"count"`
}

// Hour is one hour of the last day; Share is null without queries (never 0).
type Hour struct {
	Start   int64    `json:"start_ts"`
	Queries uint64   `json:"queries"`
	Blocked uint64   `json:"blocked"`
	Share   *float64 `json:"blocked_share"`
}

// Stats is the statistics as the page shows them.
type Stats struct {
	TopAsked   []Entry `json:"top_asked"`
	TopBlocked []Entry `json:"top_blocked"`
	TopClients []Entry `json:"top_clients"` // keys are hashes, never addresses
	Hours      []Hour  `json:"hours"`       // oldest first; an hour with no query is absent
	Estimated  bool    `json:"estimated"`   // a table was pruned: the counts are lower bounds
}

func (a *Area) serveStats(r *server.Request) server.Answer {
	unavailable := server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the DNS blocker does not answer"}}
	if a.d.Stats == nil {
		return unavailable
	}
	raw, err := a.d.Stats(r.Ctx)
	var s Stats
	if err != nil || json.Unmarshal(raw, &s) != nil {
		return unavailable
	}
	return server.Answer{Body: s.checked()}
}

// checked keeps the rows that pass the page's grammar, within the bounds.
func (s Stats) checked() Stats {
	out := Stats{TopAsked: rows(s.TopAsked, nameKey), TopBlocked: rows(s.TopBlocked, nameKey),
		TopClients: rows(s.TopClients, hashKey), Hours: []Hour{}, Estimated: s.Estimated}
	for _, h := range s.Hours[max(0, len(s.Hours)-maxHours):] {
		if h.Queries > 0 && h.Blocked <= h.Queries && h.Share != nil && *h.Share >= 0 && *h.Share <= 1 {
			out.Hours = append(out.Hours, h)
		}
	}
	return out
}

func rows(in []Entry, ok func(string) bool) []Entry {
	out := []Entry{}
	for _, e := range in {
		if len(out) < maxRows && ok(e.Key) {
			out = append(out, e)
		}
	}
	return out
}

func nameKey(k string) bool { return len(names([]string{k})) == 1 }

// hashKey is true for a lower-case hex hash: never an address reaches the page.
func hashKey(k string) bool {
	return len(k) == clientHash && strings.Trim(k, "0123456789abcdef") == ""
}
