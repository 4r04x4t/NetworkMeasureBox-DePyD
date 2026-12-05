//go:build !router

package runner

import (
	"net"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"nmb/internal/iperfpub"
	"nmb/internal/speedstore"
)

// The server columns of a row (package SRVLOC): server_id, server_name, server_location,
// server_host and colo from the engine's record, or for iPerf3 from the bundled public list.
// Every text comes from the server or a list and is untrusted: control and format characters
// are dropped and the text is cut (speedstore refuses a row with a control character).

// serverTextMax is the most runes of a server text column.
const serverTextMax = 128

// serverRecord is the server part of an engine's record (each engine writes these keys).
type serverRecord struct {
	ServerID       *int64  `json:"server_id"`
	ServerName     string  `json:"server_name"`
	ServerLocation *string `json:"server_location"`
	ServerHost     string  `json:"server_host"`
	Colo           *string `json:"colo"`
}

// serverColumns fills the server columns the engine's record gives; a column the runner set
// (server_host from the plan) is kept.
func serverColumns(row *speedstore.Row, rec serverRecord) {
	if rec.ServerID != nil && *rec.ServerID > 0 {
		row.ServerID = rec.ServerID
	}
	row.ServerName = untrusted(rec.ServerName)
	if rec.ServerLocation != nil {
		row.ServerLocation = untrusted(*rec.ServerLocation)
	}
	if row.ServerHost == nil {
		row.ServerHost = untrusted(rec.ServerHost)
	}
	if rec.Colo != nil && coloOK(*rec.Colo) {
		row.Colo = ptr(*rec.Colo)
	}
}

// coloOK: a data-centre code, 1-16 ASCII letters or digits.
func coloOK(s string) bool {
	if s == "" || len(s) > 16 {
		return false
	}
	for i := range len(s) {
		if c := s[i]; !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// untrusted is s without control or format characters, trimmed and cut to serverTextMax
// runes; nil when nothing is left or s is not UTF-8.
func untrusted(s string) *string {
	if !utf8.ValidString(s) {
		return nil
	}
	var b strings.Builder
	n := 0
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		if n == serverTextMax {
			break
		}
		b.WriteRune(r)
		n++
	}
	if t := strings.TrimSpace(b.String()); t != "" {
		return &t
	}
	return nil
}

// iperfList is the bundled public iPerf3 list, read once; nil when it cannot be read.
var iperfList = sync.OnceValue(func() []iperfpub.Server {
	l, _ := iperfpub.Bundled()
	return l
})

// iperfColumns names an iPerf3 row's server from the public list ("<provider>", "<site>,
// <country>"); a server not in the list keeps its address only.
func iperfColumns(row *speedstore.Row, list []iperfpub.Server) {
	if row.ServerHost == nil {
		return
	}
	host := *row.ServerHost
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	for _, s := range list {
		if !strings.EqualFold(s.Host, host) {
			continue
		}
		if s.Provider != "" {
			row.ServerName = untrusted(s.Provider)
		}
		row.ServerLocation = untrusted(joinNonEmpty(s.Site, s.Country))
		return
	}
}

// joinNonEmpty is the non-empty parts joined by ", ".
func joinNonEmpty(parts ...string) string {
	out := parts[:0:0]
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, ", ")
}
