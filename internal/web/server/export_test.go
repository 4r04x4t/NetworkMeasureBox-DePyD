//go:build !router

package server

import (
	"encoding/base64"
	"encoding/hex"
	"net/netip"
	"nmb/internal/clock"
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

// ClockOf is the server's clock, for a topic source made in a test.
func ClockOf(s *Server) clock.Clock { return s.cfg.Clock }

// StreamWrites is the number of stream writes in progress (each with its stall timer armed).
func StreamWrites(s *Server) int64 { return s.writing.Load() }

// LargestStreamWrite is the largest single write a stream made.
func LargestStreamWrite(s *Server) int64 { return s.largestWrite.Load() }

// SetWriteTimeout changes net/http's write timer (real time) for the test of its lift.
func SetWriteTimeout(s *Server, d time.Duration) { s.writeTimeout = d }

const RingBytes = ringBytes

// CookieOf is the cookie value of a login package token.
func CookieOf(token string) string {
	raw, _ := hex.DecodeString(token)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// CloseWaits reports whether Close is waiting for the stream sources now.
func CloseWaits(s *Server) bool { return s.hub.waiting.Load() }

// SessionKeyOf is the key Request.SessionKey gives the session of token on s.
func SessionKeyOf(s *Server, token string) string { return s.sessionKeyOf(token) }
