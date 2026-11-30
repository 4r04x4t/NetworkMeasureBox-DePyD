package librespeed

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// List bounds (brief M-17 3.2).
const (
	MaxListBytes   = 64 << 10
	maxListEntries = 200
	maxOwnServers  = 8
)

// The default relative paths of an owner's server.
const (
	defaultDL    = "garbage.php"
	defaultUL    = "empty.php"
	defaultPing  = "empty.php"
	defaultGetIP = "getIP.php"
	ownName      = "own server"
)

// ErrList is a list that is too large, not a JSON array, or has no valid entry.
var ErrList = errors.New("librespeed: server list refused")

// entry is one servers.php object; unknown fields are ignored. RawMessage keeps a wrong type
// (a nested object, a number for a string) from failing the whole list: the entry is dropped.
type entry struct {
	ID      json.RawMessage `json:"id"`
	Name    json.RawMessage `json:"name"`
	Server  json.RawMessage `json:"server"`
	DL      json.RawMessage `json:"dlURL"`
	UL      json.RawMessage `json:"ulURL"`
	Ping    json.RawMessage `json:"pingURL"`
	GetIP   json.RawMessage `json:"getIpURL"`
	Sponsor json.RawMessage `json:"sponsorName"`
}

// ParseList reads a servers.php body: a JSON array of at most 200 objects within MaxListBytes.
// Bad entries are dropped and counted; a list without a valid entry is ErrList.
func ParseList(b []byte) ([]Server, int, error) {
	if len(b) > MaxListBytes {
		return nil, 0, ErrList
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
		return nil, 0, ErrList
	}
	var out []Server
	dropped := 0
	for n := 0; dec.More(); n++ {
		if n >= maxListEntries {
			return nil, 0, ErrList
		}
		var e entry
		if err := dec.Decode(&e); err != nil {
			return nil, 0, ErrList
		}
		s, err := e.server()
		if err != nil {
			dropped++
			continue
		}
		out = append(out, s)
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim(']') {
		return nil, 0, ErrList
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) || len(out) == 0 {
		return nil, 0, ErrList
	}
	return out, dropped, nil
}

func (e entry) server() (Server, error) {
	var id int
	var base, name, sponsor string
	if json.Unmarshal(e.ID, &id) != nil || id < 1 || id > 1<<30 ||
		str(e.Server, &base) != nil || str(e.Name, &name) != nil {
		return Server{}, errBadServer
	}
	if len(e.Sponsor) > 0 && str(e.Sponsor, &sponsor) != nil {
		return Server{}, errBadServer
	}
	s, err := ParseServerURL(base, false)
	if err != nil || !goodText(name) || !goodText(sponsor) {
		return Server{}, errBadServer
	}
	s.ID, s.Name, s.Sponsor = id, name, sponsor
	for _, p := range []struct {
		raw json.RawMessage
		to  *string
	}{{e.DL, &s.DL}, {e.UL, &s.UL}, {e.Ping, &s.Ping}, {e.GetIP, &s.GetIP}} {
		if str(p.raw, p.to) != nil || !goodPath(*p.to, false) {
			return Server{}, errBadServer
		}
	}
	return s, nil
}

// str decodes a JSON string of at most maxField bytes.
func str(raw json.RawMessage, to *string) error {
	if len(raw) == 0 || len(raw) > maxField+2 || raw[0] != '"' {
		return errBadServer
	}
	if err := json.Unmarshal(raw, to); err != nil || len(*to) > maxField {
		return errBadServer
	}
	return nil
}

// ParseOwn reads the owner's servers ([speedtest] librespeed_servers): at most 8 URL items;
// bad items are dropped and counted. The four paths are the backend defaults under the path.
func ParseOwn(items []string) ([]Server, int) {
	var out []Server
	dropped := 0
	for _, it := range items {
		s, err := ParseServerURL(it, true)
		if err != nil || len(out) >= maxOwnServers {
			dropped++
			continue
		}
		s.Name = ownName
		s.DL, s.UL, s.Ping, s.GetIP = defaultDL, defaultUL, defaultPing, defaultGetIP
		out = append(out, s)
	}
	return out, dropped
}

// merge puts the owner's servers first, then the list, without a second entry of one host and
// port.
func merge(own, list []Server) []Server {
	seen := map[string]bool{}
	var out []Server
	for _, s := range append(append([]Server{}, own...), list...) {
		if seen[s.key()] {
			continue
		}
		seen[s.key()] = true
		out = append(out, s)
	}
	return out
}
