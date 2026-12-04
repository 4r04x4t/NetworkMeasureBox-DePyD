//go:build !router

package adblock

import (
	"net/netip"
	"strings"

	"nmb/internal/web/server"
)

// Package G4a: the owner's local DNS records (a name to an address), answered by the blocker to
// the owner's segments only. The blocker checks each record again; this side keeps what it shows
// to names and addresses that parse.

// Record is one local name with one address.
type Record struct {
	Name string `json:"name"`
	Addr string `json:"addr"`
}

// maxRecords is the blocker's MaxRecords.
const maxRecords = 200

// recordsOf keeps the blocker's records to names and addresses that parse.
func recordsOf(in []Record) []Record {
	out := []Record{}
	for _, r := range in {
		a, err := netip.ParseAddr(r.Addr)
		if len(out) < maxRecords && err == nil && len(names([]string{r.Name})) == 1 {
			out = append(out, Record{Name: r.Name, Addr: a.String()})
		}
	}
	return out
}

// serveRecords adds or removes a record. The audit keeps the verb and on/off only: the name and
// the address describe the owner's network.
func (a *Area) serveRecords(r *server.Request) server.Answer {
	on := r.Body.Bool("enabled")
	addr := strings.TrimSpace(r.Body.Str("addr"))
	if _, err := netip.ParseAddr(addr); err != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "not an address", Issues: []server.Issue{{Field: "addr", Code: "invalid"}}}}
	}
	return a.do(r, Action{Verb: "records.set", Name: r.Body.Str("name"), Addr: addr, Enabled: &on}, "name", RouteRecs, onOff(on))
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}
