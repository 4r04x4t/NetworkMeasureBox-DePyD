//go:build !router

package wifi

import "errors"

// Network is one network the station may join (package WIFI-CLIENT): the settings' one, a
// scanned one the owner picked or a saved one. Pass is never printed (Secret).
type Network struct {
	SSID   string `json:"ssid"`
	Pass   Secret `json:"pass,omitempty"`
	Hidden bool   `json:"hidden,omitempty"`
}

// The refusals of Network.Check.
var (
	ErrSSID = errors.New("wifi: the network name is not 1 to 32 bytes without control characters")
	ErrPass = errors.New("wifi: the passphrase is not 8 to 63 printable characters or 64 hex digits")
)

// Check applies wpa_supplicant's own limits to a network to join.
func (n Network) Check() error {
	if n.SSID == "" || !ssidOK(n.SSID) {
		return ErrSSID
	}
	if !passOK(string(n.Pass)) {
		return ErrPass
	}
	return nil
}

// Open says the network has no passphrase.
func (n Network) Open() bool { return n.Pass == "" }

func (p Plan) network() Network { return Network{SSID: p.SSID, Pass: p.Pass, Hidden: p.Hidden} }

// ssidOK: at most 32 bytes, no control character (the bytes go to wpa_supplicant as hex).
func ssidOK(s string) bool {
	if len(s) > 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return false
		}
	}
	return true
}
