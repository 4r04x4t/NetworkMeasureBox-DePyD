// Package portalstate reads nmb-netd's published captive portal state (package GAPS-6 item 6)
// for nmbd's speed runner and outage detector; small on purpose (the router build links it).
package portalstate

import (
	"encoding/json"
	"io"
	"os"
)

// File is where nmb-netd publishes the guest link's state (netdsvc.PortalFile).
const File = "/run/nmb-netd/portal.json"

// HeldUplink reads the published state: true while a portal holds the link that carries the
// uplink (no speed test and no outage of the line counts then). A missing or bad file is false.
func HeldUplink(path string) bool {
	f, err := os.Open(path) // #nosec G304 -- nmb-netd's fixed runtime file
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	var v struct {
		State  string `json:"state"`
		Uplink bool   `json:"holds_uplink"`
	}
	return json.NewDecoder(io.LimitReader(f, 512)).Decode(&v) == nil && v.Uplink && v.State == "portal"
}
