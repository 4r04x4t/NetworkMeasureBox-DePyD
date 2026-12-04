//go:build !router

package ovpn

import (
	"errors"
	"net/netip"
	"path"
	"slices"
	"strconv"
	"strings"
)

// Fixed names of the server (brief N-14 4.2).
const (
	Link      = "nmbovpn0"    // netd trusts only this link as OpenVPN's (with LinkAlias)
	LinkAlias = "nmb:openvpn" // set by the service on the tun link once OpenVPN made it
	Ciphers   = "AES-256-GCM:CHACHA20-POLY1305"
	// Files in the state folder.
	FileCA       = "ca.crt"
	FileCAKey    = "ca.key"
	FileCert     = "server.crt"
	FileKey      = "server.key"
	FileCRL      = "crl.pem"
	FileTLSCrypt = "tls-crypt.key"
	DirCCD       = "ccd"
)

// LinkKinds are the kinds of OpenVPN's link: "ovpn" with the kernel's data channel offload
// (OpenVPN 2.6+ uses it when the module is there), else "tun".
var LinkKinds = []string{"ovpn", "tun"}

// allowed is the closed list of directives the writer can emit (REQ-RM-1210: no script hook,
// no plugin, no second config, no chroot, no log file; script-security stays at its default).
var allowed = []string{"port", "proto", "dev", "dev-type", "ca", "cert", "key", "crl-verify", "tls-crypt",
	"dh", "tls-version-min", "topology", "server", "server-ipv6", "client-config-dir", "ccd-exclusive", "push",
	"keepalive", "data-ciphers", "management", "management-client-user", "persist-key", "persist-tun",
	"verb", "explicit-exit-notify", "remote-cert-tls"}

// ServerConf is everything server.conf is made of; all values are typed.
type ServerConf struct {
	Settings Settings
	Dir      string       // the state folder (absolute)
	Mgmt     string       // the management socket path (absolute)
	User     string       // the user that may connect to it
	DNS      []netip.Addr // the resolvers pushed (the box's tunnel address or the settings' list)
}

// ErrConf is the error of a value that cannot be written as one safe token.
var ErrConf = errors.New("ovpn: config value refused")

// writer emits one directive per line from checked tokens only (KF-0014, REQ-RM-1133).
type writer struct {
	b   strings.Builder
	err error
}

func (w *writer) line(name string, args ...string) {
	if w.err != nil {
		return
	}
	if !slices.Contains(allowed, name) {
		w.err = ErrConf
		return
	}
	for _, a := range args {
		if !token(a) {
			w.err = ErrConf
			return
		}
	}
	w.b.WriteString(strings.Join(append([]string{name}, args...), " ") + "\n")
}

// push writes push "<option> <args>" with the same token rule inside the quotes.
func (w *writer) push(args ...string) {
	for _, a := range args {
		if !token(a) {
			w.err = ErrConf
			return
		}
	}
	if w.err == nil {
		w.b.WriteString(`push "` + strings.Join(args, " ") + "\"\n")
	}
}

// token: a non-empty word of letters, digits and . _ : / - (no space, quote, #, ; or newline).
func token(s string) bool {
	if s == "" || len(s) > 255 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(nameByte(c) || c == '.' || c == ':' || c == '/') {
			return false
		}
	}
	return true
}

// Write makes server.conf; an invalid input is an error, never a partial file.
func (c ServerConf) Write() ([]byte, error) {
	s := c.Settings
	if s.Check() != nil || !path.IsAbs(c.Dir) || !path.IsAbs(c.Mgmt) {
		return nil, ErrConf
	}
	f := func(n string) string { return path.Join(c.Dir, n) }
	w := &writer{}
	w.line("port", strconv.Itoa(int(s.Port)))
	w.line("proto", map[string]string{"udp": "udp6", "tcp": "tcp6-server"}[s.Proto])
	w.line("dev", Link)
	w.line("dev-type", "tun")
	w.line("ca", f(FileCA))
	w.line("cert", f(FileCert))
	w.line("key", f(FileKey))
	w.line("crl-verify", f(FileCRL))
	w.line("tls-crypt", f(FileTLSCrypt))
	w.line("dh", "none")
	w.line("tls-version-min", "1.2")
	w.line("remote-cert-tls", "client")
	w.line("topology", "subnet")
	w.line("server", s.Subnet4.Addr().String(), mask(s.Subnet4.Bits()))
	if s.Subnet6.IsValid() {
		w.line("server-ipv6", s.Subnet6.String())
	}
	w.line("client-config-dir", f(DirCCD))
	w.line("ccd-exclusive")
	c.pushes(w)
	w.line("keepalive", "10", "120")
	w.line("data-ciphers", Ciphers)
	w.line("management", c.Mgmt, "unix")
	w.line("management-client-user", c.User)
	w.line("persist-key")
	w.line("persist-tun")
	if s.Proto == "udp" {
		w.line("explicit-exit-notify", "1")
	}
	w.line("verb", "3")
	if w.err != nil {
		return nil, w.err
	}
	return []byte(w.b.String()), nil
}

func (c ServerConf) pushes(w *writer) {
	w.push("redirect-gateway", "def1", "bypass-dhcp")
	if c.Settings.Subnet6.IsValid() {
		w.push("route-ipv6", "2000::/3")
	}
	for _, a := range c.DNS {
		if a.Is4() {
			w.push("dhcp-option", "DNS", a.String())
		} else {
			w.push("dhcp-option", "DNS6", a.String())
		}
	}
}

// mask is the dotted IPv4 netmask of a prefix length (Check keeps it in 0..32).
func mask(bits int) string {
	m := ^uint32(0) << (32 - bits)
	return netip.AddrFrom4([4]byte{byte(m >> 24), byte(m >> 16), byte(m >> 8), byte(m)}).String()
}
