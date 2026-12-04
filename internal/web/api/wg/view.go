//go:build !router

package wg

// Peer is one peer as the page shows it; null where it is not known.
type Peer struct {
	Name      string  `json:"name"`
	IPv4      string  `json:"ipv4"`
	IPv6      string  `json:"ipv6,omitempty"`
	PublicKey string  `json:"public_key"`
	Created   int64   `json:"created_ts"`
	State     string  `json:"state"`
	Endpoint  *string `json:"endpoint"`
	Handshake *int64  `json:"latest_handshake_ts"`
	AgeS      *int64  `json:"handshake_age_s"`
	Online    *bool   `json:"online"`
	Rx        *uint64 `json:"rx_bytes"`
	Tx        *uint64 `json:"tx_bytes"`
}

// View is the server's status (brief N-13 4.5).
type View struct {
	Supported   bool     `json:"supported"`
	Reason      string   `json:"reason,omitempty"`
	Enabled     bool     `json:"enabled"`
	State       string   `json:"state"`
	Code        string   `json:"code,omitempty"`
	Mismatch    string   `json:"mismatch,omitempty"`
	Link        *string  `json:"link"`
	ListenPort  *uint16  `json:"listen_port"`
	ServerKey   *string  `json:"server_public_key"`
	Port        uint16   `json:"port"`
	Subnet4     string   `json:"subnet"`
	Subnet6     string   `json:"subnet_ipv6"`
	DNS         []string `json:"dns"`
	Endpoint    string   `json:"public_endpoint"`
	ClockSynced bool     `json:"clock_synced"`
	Register    string   `json:"register"`
	Total       int      `json:"peers_total"`
	Online      *int     `json:"peers_online"`
	Peers       []Peer   `json:"peers"`
	Suggestion  string   `json:"endpoint_suggestion"`
	Forwarding  Fwd      `json:"forwarding"`
}

// Fwd is netd's report of the VPN's rules and forwarding.
type Fwd struct {
	State       string `json:"state"`
	Forwarding  bool   `json:"forwarding"`
	Forwarding6 bool   `json:"forwarding6"`
	Reason6     string `json:"reason6,omitempty"`
}

// clean keeps the codes to the code grammar, so the page shows a translation key, never text.
func (v *View) clean() bool {
	if !Word(v.State) || v.State == "" || !Word(v.Register) {
		return false
	}
	if v.Forwarding.State == "" {
		v.Forwarding.State = "off"
	}
	for _, p := range []*string{&v.Reason, &v.Code, &v.Mismatch, &v.Forwarding.State, &v.Forwarding.Reason6} {
		if !Word(*p) {
			*p = "internal"
		}
	}
	for _, p := range v.Peers {
		if !Word(p.State) || !name32(p.Name) {
			return false
		}
	}
	if v.Peers == nil {
		v.Peers = []Peer{}
	}
	return true
}

// Word keeps a code to the code grammar (lower case, digits, "_"; at most 40 bytes).
func Word(s string) bool {
	if len(s) > 40 {
		return false
	}
	for i := range len(s) {
		if c := s[i]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}
