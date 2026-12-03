//go:build !router

package backup

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strings"

	"nmb/internal/config/schema"
)

// The archive: one JSON document, the parts the services own beside each other. A part that
// was not reachable when the archive was made is absent (null), and a restore leaves it alone.
const (
	Format     = "nmb-settings"
	Version    = 1
	MaxArchive = 512 << 10 // bytes of the archive's text
	maxConfig  = 64 << 10  // root's nmb.conf
	maxRules   = 500       // each of the blocker's allow and deny lists (adblock svc.MaxRules)
	maxLists   = 16
	maxPeers   = 250
	maxName    = 253
)

// Archive is the downloaded file.
type Archive struct {
	Format  string `json:"format"`
	Version int    `json:"version"`
	Made    int64  `json:"made_ts"`
	// Secrets: root's file kept its secret values; otherwise each is cut to "key =" and named in
	// Redacted.
	Secrets  bool     `json:"secrets"`
	Redacted []string `json:"redacted,omitempty"`
	// Config is root's nmb.conf as text. It is shown in a restore's diff, never written: root's
	// file is changed only by root (the nmb-config tool).
	Config    *string      `json:"config"`
	Overrides *string      `json:"overrides"` // the web page's override file; "" when none
	Adblock   *AdblockPart `json:"adblock"`
	WG        *WGPart      `json:"wireguard"`
}

// AdblockPart is the blocker's owner settings: on or off, the presets on, the own lists.
type AdblockPart struct {
	On    bool     `json:"on"`
	Lists []string `json:"lists"`
	Allow []string `json:"allow"`
	Deny  []string `json:"deny"`
}

// WGPart is the WireGuard server's settings and its devices' public data. No private key is
// ever in it: the server's key stays on the box, and a device's key never was on it.
type WGPart struct {
	Enabled  bool       `json:"enabled"`
	Settings WGSettings `json:"settings"`
	Peers    []WGPeer   `json:"peers"`
}

// WGSettings is wg.settings.set's change.
type WGSettings struct {
	Port           int64    `json:"port"`
	Subnet4        string   `json:"subnet"`
	Subnet6        string   `json:"subnet_ipv6"`
	DNS            []string `json:"dns"`
	PublicEndpoint string   `json:"public_endpoint"`
}

// WGPeer is one device: its name and public key.
type WGPeer struct {
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
}

// Parse reads an archive strictly: one JSON object of this format and version, no unknown
// member, every value within its form. The error is a short code for the page.
func Parse(b []byte) (Archive, error) {
	var a Archive
	if len(b) == 0 || len(b) > MaxArchive {
		return a, errors.New("size")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&a); err != nil || d.More() {
		return Archive{}, errors.New("not_an_archive")
	}
	if a.Format != Format || a.Version != Version {
		return Archive{}, errors.New("format")
	}
	if why := a.invalid(); why != "" {
		return Archive{}, errors.New(why)
	}
	return a, nil
}

func (a Archive) invalid() string {
	switch {
	case a.Config != nil && (len(*a.Config) > maxConfig || !text(*a.Config)):
		return "config"
	case a.Overrides != nil && (len(*a.Overrides) > 1024 || !text(*a.Overrides)):
		return "overrides"
	case a.Adblock != nil && !a.Adblock.valid():
		return "adblock"
	case a.WG != nil && !a.WG.valid():
		return "wireguard"
	}
	return ""
}

// text: UTF-8 lines without control characters other than tab.
func text(s string) bool {
	for _, r := range s {
		if r < 0x20 && r != '\n' && r != '\t' || r == 0x7f || r == 0xfffd {
			return false
		}
	}
	return true
}

func (p AdblockPart) valid() bool {
	return len(p.Lists) <= maxLists && len(p.Allow) <= maxRules && len(p.Deny) <= maxRules &&
		all(p.Lists, word) && all(p.Allow, hostName) && all(p.Deny, hostName)
}

func (p WGPart) valid() bool {
	s := p.Settings
	if s.Port < 1 || s.Port > 65535 || len(s.DNS) > 4 || len(s.PublicEndpoint) > 260 || !text(s.PublicEndpoint) || len(p.Peers) > maxPeers {
		return false
	}
	if !prefix(s.Subnet4) || s.Subnet6 != "" && !prefix(s.Subnet6) || !all(s.DNS, addr) {
		return false
	}
	return peersValid(p.Peers)
}

func peersValid(peers []WGPeer) bool {
	names := map[string]bool{}
	for _, x := range peers {
		if !word(x.Name) || len(x.Name) > 32 || !publicKey(x.PublicKey) || names[x.Name] {
			return false
		}
		names[x.Name] = true
	}
	return true
}

func prefix(s string) bool { _, err := netip.ParsePrefix(s); return err == nil }

func addr(s string) bool { _, err := netip.ParseAddr(s); return err == nil }

func all(l []string, ok func(string) bool) bool {
	return !slices.ContainsFunc(l, func(s string) bool { return !ok(s) })
}

// word is a name32 or preset id: a-z 0-9 _ -, not starting with _ or -.
func word(s string) bool {
	if s == "" || len(s) > 64 || s[0] == '_' || s[0] == '-' {
		return false
	}
	return strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789_-") == ""
}

// hostName is a lower-case DNS name.
func hostName(s string) bool {
	if s == "" || len(s) > maxName || strings.HasPrefix(s, ".") || strings.HasSuffix(s, ".") || strings.Contains(s, "..") {
		return false
	}
	return strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789.-_") == ""
}

// publicKey is a WireGuard key: 32 bytes in standard base64.
func publicKey(s string) bool {
	b, err := base64.StdEncoding.DecodeString(s)
	return len(s) == 44 && err == nil && len(b) == 32
}

// Redact cuts the value of every secret key of root's file (schema class secret, and any key
// whose name says it is one) and names the keys cut.
func Redact(conf string, keys *schema.Table) (string, []string) {
	var out strings.Builder
	var cut []string
	section := ""
	for line := range strings.Lines(conf) {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			section = strings.ToLower(strings.TrimSpace(t[1 : len(t)-1]))
		}
		k, _, isKV := strings.Cut(t, "=")
		k = strings.ToLower(strings.TrimSpace(k))
		if isKV && !strings.HasPrefix(t, "#") && !strings.HasPrefix(t, ";") && secretKey(keys, section, k) {
			cut = append(cut, section+"."+k)
			out.WriteString(k + " =\n")
			continue
		}
		out.WriteString(line)
	}
	return out.String(), cut
}

func secretKey(keys *schema.Table, section, k string) bool {
	if key, ok := keys.Lookup(section + "." + k); ok {
		return key.Class == schema.ClassSecret
	}
	for _, w := range []string{"token", "secret", "password", "passwd", "passphrase", "key", "psk"} {
		if strings.Contains(k, w) {
			return true
		}
	}
	return false
}
