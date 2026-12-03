package dhcpd

import (
	"bytes"
	"net/netip"
)

// ResolverFiles are read in order for the DNS servers handed to LAN clients: systemd-resolved's
// upstream list first (its /etc/resolv.conf names only 127.0.0.53), then the system's file.
var ResolverFiles = []string{"/run/systemd/resolve/resolv.conf", "/etc/resolv.conf"}

// DNSFrom gives at most three IPv4 nameservers of the first file that has one; loopback,
// link-local and unspecified addresses are useless to a LAN client and left out. Until N-12
// serves DNS on the LAN the box hands out its own upstream servers, never fixed public ones
// (brief N-05 4.5, NF-20).
func DNSFrom(read func(string) []byte) []netip.Addr {
	for _, f := range ResolverFiles {
		var out []netip.Addr
		for _, line := range bytes.Split(read(f), []byte("\n")) {
			fields := bytes.Fields(line)
			if len(fields) < 2 || string(fields[0]) != "nameserver" {
				continue
			}
			a, err := netip.ParseAddr(string(fields[1]))
			if err == nil && a.Is4() && !a.IsLoopback() && !a.IsLinkLocalUnicast() && !a.IsUnspecified() && len(out) < 3 {
				out = append(out, a)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}
