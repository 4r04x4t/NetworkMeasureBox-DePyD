//go:build !router

package ookla

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The server list of the pinned program (package AUTO follow-up; Python speed/ookla.py@ad3758c
// _fetch_master_server_list): "speedtest --servers --format=json" names the servers nearest to
// the box, nearest first, as {"type":"serverList","servers":[{id,host,port,name,location,
// country}]}. Version 1.2.0 gives no distance; one is kept only when the program sends it.

// Bounds of the list.
const (
	MaxServers  = 100
	maxSponsor  = 128
	maxLocation = 128
	maxCountry  = 64
	maxDistance = 20100 // km: half the equator; more is not a distance on Earth
	typeSrvList = "serverList"
)

// ServerInfo is one server of the list; Distance nil when the program gives none.
type ServerInfo struct {
	ID       uint32   `json:"id"`
	Sponsor  string   `json:"sponsor"`
	Location string   `json:"location"`
	Country  string   `json:"country"`
	Distance *float64 `json:"distance_km,omitempty"`
}

// ErrServerList refuses an output that is not the program's server list.
var ErrServerList = errors.New("ookla: not a server list")

// serversArgv is the fixed argument list of the list (no test is run).
func serversArgv() []string {
	return []string{"--servers", "--format=json", "--accept-license", "--accept-gdpr"}
}

type listRaw struct {
	Type    string       `json:"type"`
	Servers []listServer `json:"servers"`
}

type listServer struct {
	ID       json.RawMessage `json:"id"`
	Name     string          `json:"name"`
	Location string          `json:"location"`
	Country  string          `json:"country"`
	Distance *json.Number    `json:"distance"`
}

// ParseServers reads the list strictly: type serverList, at most MaxServers servers (more is
// refused, not cut), each id a whole number 1..2^31-1 given once, each text valid UTF-8 without
// control characters within its bound; a server that breaks a rule refuses the list.
func ParseServers(stdout []byte) ([]ServerInfo, error) {
	dec := json.NewDecoder(bytes.NewReader(stdout))
	dec.UseNumber()
	var raw listRaw
	if err := dec.Decode(&raw); err != nil || raw.Type != typeSrvList || len(raw.Servers) > MaxServers {
		return nil, ErrServerList
	}
	out := make([]ServerInfo, 0, len(raw.Servers))
	seen := map[uint32]bool{}
	for _, r := range raw.Servers {
		s, ok := serverOf(r)
		if !ok || seen[s.ID] {
			return nil, ErrServerList
		}
		seen[s.ID] = true
		out = append(out, s)
	}
	return out, nil
}

func serverOf(r listServer) (ServerInfo, bool) {
	digits := string(r.ID)
	if digits == "" || len(digits) > 10 || strings.Trim(digits, "0123456789") != "" {
		return ServerInfo{}, false
	}
	id, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || id < 1 || id > maxServerID {
		return ServerInfo{}, false
	}
	s := ServerInfo{ID: uint32(id), Sponsor: r.Name, Location: r.Location, Country: r.Country} // #nosec G115 -- checked
	if !text(s.Sponsor, maxSponsor) || s.Sponsor == "" || !text(s.Location, maxLocation) || !text(s.Country, maxCountry) {
		return ServerInfo{}, false
	}
	if r.Distance != nil {
		d, ok := distanceOf(*r.Distance)
		if !ok {
			return ServerInfo{}, false
		}
		s.Distance = &d
	}
	return s, true
}

// distanceOf is a listed distance within 0..maxDistance.
func distanceOf(n json.Number) (float64, bool) {
	d, err := n.Float64()
	return d, err == nil && !math.IsNaN(d) && d >= 0 && d <= maxDistance
}

// text: valid UTF-8, at most max bytes, no control character.
func text(s string, max int) bool {
	if len(s) > max || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return false
		}
	}
	return true
}
