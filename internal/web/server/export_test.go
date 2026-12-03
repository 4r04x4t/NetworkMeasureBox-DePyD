//go:build !router

package server

import (
	"net/netip"
	"time"
)

// SetHeaderTimeout shortens net/http's header timer, which runs on real time, for the one test
// that waits for it.
func SetHeaderTimeout(s *Server, d time.Duration) { s.headerTimeout = d }

// For the tests of the parsers and tables that have no HTTP form of their own.

func ParseBody(raw []byte, fields []Field) (Values, *Error) { return parseBody(raw, fields) }

func ParseQuery(raw string, params []Field, lang bool) (Values, *Error) {
	return parseQuery(raw, params, lang)
}

func HostAllowed(header string, local netip.Addr, names []string) bool {
	return hostAllowed(header, local, names)
}

func StatusOf(code string) int { return statusOf(code) }

// RateTable is a table of one class for the bound test.
type RateTable = rateTable

func NewReadTable() *RateTable { return newRateTable(readInterval, readBurst) }

func (t *RateTable) Take(a netip.Addr, now time.Duration) (bool, time.Duration) {
	return t.take(addrKey(a), now)
}

func (t *RateTable) Size() int { return t.size() }

const MaxRateKeys = maxRateKeys

// CredentialsFields are the declared members of sys.credentials (FuzzCredentialsBody).
func CredentialsFields() []Field { return credentialsRoute("x", "/api/x").Body }

// WeakValues is the server's copy of F-04a's weak list (TestWeakListMatchesConfig).
func WeakValues() []string { return weakValues }
