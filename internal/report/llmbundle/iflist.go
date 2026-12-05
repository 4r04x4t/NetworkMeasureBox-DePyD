//go:build !router

package llmbundle

import (
	"context"
	"strconv"
	"strings"
)

// Section 4: every link of the box (Python's get_dynamic_interfaces) and the DNS interception
// test. The MAC address is written as read; the scrubber turns it into a stable pseudonym.

const (
	maxLinks    = 64
	v6PerLink   = 2
	arphrdEther = "1"
	arphrdLoop  = "772"
	arphrdNone  = "65534" // tunnels without a hardware address (WireGuard, tun)
)

// linkKind is the link's kind from sysfs.
func linkKind(f Files, name string) string {
	if _, err := f.Read(sysNet+"/"+name+"/phy80211/name", fileMax); err == nil {
		return "wifi"
	}
	switch t, _ := sysValue(f, name, "type"); t {
	case arphrdLoop:
		return "loopback"
	case arphrdNone:
		return "vpn tunnel"
	case arphrdEther:
		if _, err := f.Read(sysNet+"/"+name+"/bridge/bridge_id", fileMax); err == nil {
			return "bridge"
		}
		return "ethernet"
	}
	return "other"
}

func linkRow(f Files, l Link) string {
	var v4, v6 []string
	for _, p := range l.Addrs {
		if p.Addr().Is4() {
			v4 = append(v4, p.String())
		} else if len(v6) < v6PerLink {
			v6 = append(v6, p.String())
		}
	}
	name := l.Name
	if !validIface(name) {
		name = "?"
	}
	mac, state, speed := dash, dash, dash
	if validIface(l.Name) {
		mac = orNA(sysValue(f, l.Name, "address"))
		state = orNA(sysValue(f, l.Name, "operstate"))
		if s, ok := sysValue(f, l.Name, "speed"); ok && !strings.HasPrefix(s, "-") {
			speed = s + " Mbps"
		}
	}
	return row(code(name), linkKind(f, name), "**"+cell(state)+"**", code(mac), cell(strconv.Itoa(l.MTU)),
		cell(strings.Join(v4, ", ")), cell(strings.Join(v6, ", ")), cell(speed))
}

func writeInterfaces(_ context.Context, in *input) ([]string, error) {
	if in.linkErr != nil {
		return nil, in.linkErr
	}
	out := header("Interface", "Type", "State", "MAC Address", "MTU", "IPv4", "IPv6", "Speed")
	for i, l := range in.links {
		if i == maxLinks {
			out = append(out, "- … more links left out")
			break
		}
		out = append(out, linkRow(in.d.Files, l))
	}
	return append(out, "", interceptLine(in)), nil
}

// interceptLine is the DNS interception test (a query to an address where no server exists).
func interceptLine(in *input) string {
	const head = "- **DNS Interception Test** (query to `192.0.2.53`, where no server exists): "
	switch {
	case !in.fresh:
		return head + notFresh
	case in.act.interceptErr != nil:
		return head + "could not run (" + reasonOf(in.act.interceptErr) + ")."
	case in.act.intercept:
		return head + "⚠️ an answer came back, so a device or the ISP intercepts DNS on port 53."
	}
	return head + "no answer, so plain DNS is not intercepted."
}
