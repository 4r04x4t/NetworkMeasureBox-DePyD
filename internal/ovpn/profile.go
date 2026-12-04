//go:build !router

package ovpn

import (
	"errors"
	"strconv"
	"strings"
)

// ProfileIn is what a client profile is made of. The key is the one just issued: it goes into
// this profile once and is never kept (owner Q3).
type ProfileIn struct {
	Name     string
	Host     string // from ParseEndpoint
	Port     uint16
	Proto    string // udp or tcp
	CA       []byte // PEM
	Cert     []byte // PEM
	Key      []byte // PEM
	TLSCrypt []byte // static key text
}

// ErrProfile is the error of a profile that cannot be made from its inputs (no placeholder).
var ErrProfile = errors.New("ovpn: profile inputs refused")

// Profile makes the .ovpn text with inline ca, cert, key and tls-crypt (brief N-14 4.5).
func Profile(in ProfileIn) ([]byte, error) {
	if CheckName(in.Name) != nil || in.Port == 0 || (in.Proto != "udp" && in.Proto != "tcp") {
		return nil, ErrProfile
	}
	if h, _, ok := ParseEndpoint(in.Host, in.Port); !ok || h != in.Host {
		return nil, ErrProfile
	}
	if _, err := ParseCert(in.CA); err != nil {
		return nil, ErrProfile
	}
	if _, _, err := Pair(in.Cert, in.Key); err != nil {
		return nil, ErrProfile
	}
	if _, err := ParseStaticKey(in.TLSCrypt); err != nil {
		return nil, ErrProfile
	}
	var b strings.Builder
	b.WriteString("# NetworkMeasureBox OpenVPN client profile: " + in.Name + "\n")
	for _, l := range []string{"client", "dev tun", "proto " + in.Proto,
		"remote " + in.Host + " " + strconv.Itoa(int(in.Port)), "resolv-retry infinite", "nobind",
		"persist-key", "persist-tun", "remote-cert-tls server", "verify-x509-name " + ServerName + " name",
		"tls-version-min 1.2", "data-ciphers " + Ciphers, "verb 3"} {
		b.WriteString(l + "\n")
	}
	for _, blk := range []struct {
		tag  string
		body []byte
	}{{"ca", in.CA}, {"cert", in.Cert}, {"key", in.Key}, {"tls-crypt", in.TLSCrypt}} {
		b.WriteString("<" + blk.tag + ">\n" + strings.TrimSpace(string(blk.body)) + "\n</" + blk.tag + ">\n")
	}
	return []byte(b.String()), nil
}
