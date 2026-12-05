//go:build !router

package ovpn

import "nmb/internal/web/api/wg"

// Session is a connected client as OpenVPN's management socket says.
type Session struct {
	Real     string `json:"real,omitempty"`
	Virtual4 string `json:"virtual4,omitempty"`
	Virtual6 string `json:"virtual6,omitempty"`
	RxBytes  uint64 `json:"rx_bytes"`
	TxBytes  uint64 `json:"tx_bytes"`
	Since    int64  `json:"since,omitempty"`
}

// Client is one recorded client; online is null when the management socket did not answer.
type Client struct {
	Name     string   `json:"name"`
	Created  int64    `json:"created"`
	NotAfter int64    `json:"not_after"`
	Migrated bool     `json:"migrated,omitempty"`
	Online   *bool    `json:"online"`
	Session  *Session `json:"session,omitempty"`
}

// Settings are the server's settings as the page edits them.
type Settings struct {
	Enabled        bool     `json:"enabled"`
	Proto          string   `json:"proto"`
	Port           uint16   `json:"port"`
	Subnet4        string   `json:"subnet"`
	Subnet6        string   `json:"subnet_ipv6"`
	DNS            []string `json:"dns"`
	PublicEndpoint string   `json:"public_endpoint"`
	LANAccess      bool     `json:"lan_access"`
}

// Fwd is netd's word on the rules and forwarding.
type Fwd struct {
	State      string `json:"state"`
	Forwarding bool   `json:"forwarding"`
}

// View is the server's status (svc.Status' form; the serial stays on the box).
type View struct {
	State      string   `json:"state"`
	Reason     string   `json:"reason,omitempty"`
	Settings   Settings `json:"settings"`
	Clients    []Client `json:"clients"`
	Forwarding Fwd      `json:"forwarding"`
	DNSSource  string   `json:"dns_source"`
}

// clean keeps the codes to the code grammar, so the page shows a translation key, never text.
func (v *View) clean() bool {
	if v.State == "" || !wg.Word(v.State) || !wg.Word(v.DNSSource) {
		return false
	}
	if v.Forwarding.State == "" {
		v.Forwarding.State = "off"
	}
	for _, p := range []*string{&v.Reason, &v.Forwarding.State} {
		if !wg.Word(*p) {
			*p = "internal"
		}
	}
	for _, c := range v.Clients {
		if !clientName(c.Name) {
			return false
		}
	}
	if v.Clients == nil {
		v.Clients = []Client{}
	}
	if v.Settings.DNS == nil {
		v.Settings.DNS = []string{}
	}
	return true
}
