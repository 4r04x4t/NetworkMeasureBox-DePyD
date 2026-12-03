package link

import "nmb/platform/linux/rtnl"

// Link classes (F-04d 4.8.2 LinkClass). N-17 builds the full classifier; Classify is the
// kernel-facts fallback used until it lands (N01-R03: never by name).
const (
	ClassWired    = "wired"
	ClassWireless = "wireless"
	ClassUSB      = "usb_dongle"
	ClassTether   = "usb_tether"
	ClassVPN      = "vpn"
	ClassVirtual  = "virtual"
	ClassLoopback = "loopback"
	ClassOther    = "other"
)

const (
	arphrdEther    = 1
	arphrdLoopback = 772
	arphrdNone     = 65534
)

// Classifier gives a link's class from kernel facts.
type Classifier func(l rtnl.Link) string

// Classify is the fallback Classifier: kind first (wireguard, tun and similar are VPN), then the
// ARP type; an Ethernet link with a parent device is wired.
func Classify(l rtnl.Link) string {
	switch l.Kind {
	case "":
	case "wireguard", "tun", "ipip", "gre", "sit", "ip6tnl", "vti", "xfrm":
		return ClassVPN
	default:
		return ClassVirtual
	}
	switch l.ARPType {
	case arphrdLoopback:
		return ClassLoopback
	case arphrdNone:
		return ClassVPN
	case arphrdEther:
		if l.ParentDev != "" || l.Parent == 0 {
			return ClassWired
		}
	}
	return ClassOther
}

func remote(class string) bool { return class == ClassVPN }
