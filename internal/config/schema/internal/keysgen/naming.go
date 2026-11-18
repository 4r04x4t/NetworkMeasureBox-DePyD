package keysgen

import (
	"strings"
	"unicode"
)

// initialisms are the name parts written in capitals (Go's naming conventions, staticcheck ST1003).
func initialisms() map[string]string {
	return map[string]string{
		"api": "API", "cidr": "CIDR", "dhcp": "DHCP", "dmz": "DMZ", "dns": "DNS", "http": "HTTP", "https": "HTTPS",
		"id": "ID", "ids": "IDs", "ip": "IP", "ipv4": "IPv4", "ipv6": "IPv6", "isp": "ISP", "lacp": "LACP",
		"lag": "LAG", "lan": "LAN", "mac": "MAC", "mb": "MB", "ms": "MS", "ooni": "OONI", "pppoe": "PPPoE",
		"psk": "PSK", "rtr": "RTR", "smtp": "SMTP", "sqm": "SQM", "ssid": "SSID", "tcp": "TCP", "tls": "TLS",
		"ttl": "TTL", "udp": "UDP", "upnp": "UPnP", "url": "URL", "usb": "USB", "vlan": "VLAN", "wan": "WAN",
		"wan2": "WAN2", "wlan": "WLAN", "kb": "KB", "qr": "QR",
	}
}

// GoName turns a name of the tables ("guest_wifi", "wan2_ip", "802.3ad") into a Go identifier
// part: each run of letters and digits title-cased or written as its initialism.
func GoName(s string) string {
	parts := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !(r <= unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)))
	})
	var b strings.Builder
	caps := initialisms()
	for _, p := range parts {
		if w, ok := caps[p]; ok {
			b.WriteString(w)
			continue
		}
		b.WriteString(strings.ToUpper(p[:1]) + p[1:])
	}
	return b.String()
}
