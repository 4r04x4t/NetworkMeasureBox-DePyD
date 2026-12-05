//go:build !router

package serve

import (
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/miekg/dns"
)

// The query log (package ADB-LISTS 3): the last LogCap answered queries in a ring in the
// blocker's memory, never written to disk; a restart starts empty. A client is kept only as the
// anonymous code the statistics card shows (QueryStats.ClientCode), never as its address, so
// neither the page nor the control socket's export can name it. It is on by default, as
// Python's query_logging was (adblock.py@ad3758c:210); the owner can switch it off, which also
// empties it. The owner's page reads it over the control socket (verb "querylog").

// Bounds of the log.
const (
	LogCap   = 2000 // entries kept (Python's max_query_log)
	LogShown = 100  // entries in one reply at most
)

// LogEntry is one query: when, from where, what, and the outcome with its reason (a rule kind of
// package match when a rule decided, else how it was answered).
type LogEntry struct {
	Time    int64  `json:"ts"`
	Client  string `json:"client"` // the anonymous client code; "" when unknown
	Name    string `json:"name"`   // lower case, without the final dot
	Type    string `json:"type"`   // "A", "AAAA", ... or "TYPE65"
	Blocked bool   `json:"blocked"`
	Why     string `json:"why"`
}

type logSlot struct {
	at      int64
	client  string // anonymous code, never an address
	name    string
	qtype   uint16
	blocked bool
	why     string
}

// QueryLog is safe for concurrent use; the zero value is an empty log that is on and keeps no
// client (Code nil: fail closed).
type QueryLog struct {
	Code func(netip.Addr) string // the statistics' anonymous client code
	off  atomic.Bool
	mu   sync.Mutex
	ring [LogCap]logSlot
	next int
	n    int
}

// SetOn switches the log; off empties it.
func (l *QueryLog) SetOn(on bool) {
	l.off.Store(!on)
	if !on {
		l.mu.Lock()
		l.ring, l.next, l.n = [LogCap]logSlot{}, 0, 0
		l.mu.Unlock()
	}
}

// On says whether queries are kept.
func (l *QueryLog) On() bool { return l != nil && !l.off.Load() }

// Add keeps one query (nothing when the log is nil or off).
func (l *QueryLog) Add(now time.Time, from netip.Addr, name string, qtype uint16, blocked bool, why string) {
	if !l.On() {
		return
	}
	code := ""
	if l.Code != nil {
		code = l.Code(from)
	}
	s := logSlot{at: now.Unix(), client: code, name: strings.TrimSuffix(name, "."), qtype: qtype, blocked: blocked, why: why}
	l.mu.Lock()
	l.ring[l.next] = s
	l.next = (l.next + 1) % LogCap
	l.n = min(l.n+1, LogCap)
	l.mu.Unlock()
}

// Filter selects entries: Client is an exact anonymous code ("" any), Name a part of the name ("" any).
type Filter struct {
	Client string
	Name   string
	Limit  int // 1..LogShown; other values: LogShown
}

// Find gives the newest entries first that match f.
func (l *QueryLog) Find(f Filter) []LogEntry {
	out := []LogEntry{}
	if l == nil {
		return out
	}
	if f.Limit < 1 || f.Limit > LogShown {
		f.Limit = LogShown
	}
	want := strings.ToLower(f.Name)
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := 0; i < l.n && len(out) < f.Limit; i++ {
		s := l.ring[(l.next-1-i+LogCap)%LogCap]
		if e := s.entry(); (f.Client == "" || e.Client == f.Client) && strings.Contains(e.Name, want) {
			out = append(out, e)
		}
	}
	return out
}

func (s logSlot) entry() LogEntry {
	e := LogEntry{Time: s.at, Name: s.name, Type: dns.TypeToString[s.qtype], Blocked: s.blocked, Why: s.why}
	if e.Type == "" {
		e.Type = "TYPE" + strconv.Itoa(int(s.qtype))
	}
	e.Client = s.client
	return e
}

// outcomeWord is how a query that no rule decided was answered.
func outcomeWord(o Outcome) string {
	return [...]string{OutQuery: "", OutBlocked: "blocked", OutCache: "cache", OutForwarded: "forwarded", OutFailed: "failed",
		OutLocal: "local", OutBusy: "busy"}[o]
}
