package fakesys

import "nmb/internal/testbed/clock"

// Fact keys: the rows of the F-04d 4.12 table.
const (
	FactKernel   = "kernel"
	FactInit     = "init"
	FactLibc     = "libc"
	FactNft      = "nf_tables/nft"
	FactIP       = "ip"
	FactWifiMods = "cfg80211/mac80211"
	FactHwsim    = "mac80211_hwsim"
	FactLandlock = "landlock"
	FactWatchdog = "watchdog"
	FactPkg      = "package manager"
	FactVar      = "/var"
	FactFirewall = "firewall manager"
	FactNetMgr   = "network manager"
	FactNetTools = "ethtool, tc, iptables, ss"
	FactHostapd  = "hostapd / wpa_supplicant"
	FactIw       = "iw"
	FactPppd     = "pppd + PPPoE plugin"
	FactDnsmasq  = "dnsmasq"
	FactDHCP     = "DHCP client"
	FactWG       = "WireGuard"
	FactBonding  = "bonding / 802.1q / bridge"
	FactSeccomp  = "seccomp / cgroup2"
)

// FactKeys lists every row of the F-04d 4.12 table, in its order.
func FactKeys() []string {
	return []string{FactKernel, FactInit, FactLibc, FactNft, FactFirewall, FactNetMgr, FactIP, FactNetTools,
		FactWifiMods, FactHwsim, FactHostapd, FactIw, FactPppd, FactDnsmasq, FactDHCP, FactWG, FactBonding,
		FactLandlock, FactSeccomp, FactWatchdog, FactPkg, FactVar}
}

// openwrtZone is the zone answer of an OpenWrt base: no IANA database (no /usr/share/zoneinfo in
// the armv8 root archive, F-06 5.1.3); the base keeps a POSIX TZ string in /etc/TZ instead. The
// kind is set to posix_tz (the choice F-06a makes for O-F04-433; C-05 may change it).
func openwrtZone() clock.ZoneDB { return clock.ZoneDB{Present: false, Kind: "posix_tz"} }

// openwrtTools is the tool table of I-01 section 7 (x86-64 guest, command -v and --version).
func openwrtTools() []Tool {
	return []Tool{
		{ID: "procd", Present: true, Path: "/sbin/procd", Version: "2026.03.13~58eb263d-r1"},
		{ID: "nft", Present: true, Path: "/usr/sbin/nft", Version: "1.1.6"},
		{ID: "dnsmasq", Present: true, Version: "2.93"},
		{ID: "hostapd", Present: false},
		{ID: "wpa_supplicant", Present: false},
		{ID: "iw", Present: false},
		{ID: "pppd", Present: true, Version: "2.5.2"},
		{ID: "ip", Present: true, Path: "/sbin/ip", Version: "BusyBox v1.37.0 applet, no -br"},
		{ID: "tc", Present: false},
		{ID: "ethtool", Present: false},
		{ID: "udhcpc", Present: true, Version: "BusyBox v1.37.0"},
		{ID: "systemctl", Present: false},
		{ID: "apk", Present: true, Version: "apk-tools 3.0.5"},
	}
}

// owColumn is what one OpenWrt column of F-04d 4.12 says beyond "same" as the x86-64 column.
type owColumn struct {
	kernel, libc, wifi, hwsim, wireguard, watchdog string
}

// backports is the cfg80211/mac80211 cell of the OpenWrt columns: backports modules.
const backports = "backports modules (6.18.55), "

func openwrtFacts(c owColumn) map[string]string {
	return map[string]string{
		FactKernel: c.kernel, FactInit: "procd + ujail + seccomp", FactLibc: c.libc,
		FactNft: "m / 1.1.6", FactFirewall: "fw4 (inet fw4)", FactNetMgr: "netifd", FactIP: "BusyBox applet",
		FactNetTools: "absent", FactWifiMods: c.wifi, FactHwsim: c.hwsim, FactHostapd: "absent (feed)",
		FactIw: "absent", FactPppd: "2.5.2", FactDnsmasq: "2.93 (service)", FactDHCP: "udhcpc, odhcp6c",
		FactWG: c.wireguard, FactBonding: "m (feed) / y / y", FactLandlock: "absent",
		FactSeccomp: "y / y (memcg v2)", FactWatchdog: c.watchdog, FactPkg: "apk-tools 3.0.5 (OpenWrt)",
		FactVar: "link to /tmp (RAM)",
	}
}

func openwrt(name, column, source string, facts map[string]string) Profile {
	return Profile{Name: name, Column: column, Source: source, Init: "procd", Facts: facts,
		Tools: openwrtTools(), ZoneDB: openwrtZone(), ZoneDBKnown: true}
}

// Profiles returns the capability profiles: the seven recorded columns of F-04d 4.12 and the
// edge cases of 5.2.4 (tool outside the listed folders, tool missing, another init system), and
// a tool in a group-writable folder (F-04d 6.2's detect vector: found, refused with permission).
func Profiles() []Profile {
	ps := []Profile{
		openwrt("openwrt-25.12-x86-64", "OpenWrt x86-64 (I-01)", "I-01 sections 6-7; F-04d 4.12",
			openwrtFacts(owColumn{"6.12.112", "musl 1.2.5", backports + "not installed", "package",
				"kmod-wireguard (feed)", "softdog etc. packages; none in guest"})),
		openwrt("openwrt-25.12-armsr-v8", "armsr v8 (I-02)", "I-02; F-04d 4.12 (tools as I-01: 'same')",
			openwrtFacts(owColumn{"6.12.112", "musl 1.2.5", backports + "loaded in guest", "package, 2 radios in guest",
				"loaded in guest", "sp805 module; none in guest"})),
		openwrt("openwrt-25.12-armsr-v7", "armsr v7 (I-03)", "I-03; F-04d 4.12 (tools as I-01: 'same')",
			openwrtFacts(owColumn{"6.12.112", "musl 1.2.5 (armhf)", backports + "not installed", "package",
				"kmod-wireguard (feed)", "none in guest"})),
		openwrt("openwrt-25.12-x86-generic", "x86/generic (I-04)", "I-04; F-04d 4.12 (tools as I-01: 'same')",
			openwrtFacts(owColumn{"6.12.112 (32-bit, PAE, NR_CPUS=4, no io_uring)", "musl 1.2.5 (i386)",
				backports + "loaded in guest", "package, 2 radios", "loaded in guest", "none in guest"})),
		rpi4(), debian(), alpine(),
	}
	deb := debian()
	return append(ps,
		deb.With("edge-tool-outside-folders", Tool{ID: "nft", Present: true, Path: "/usr/local/sbin/nft", Version: "1.1.3"}),
		deb.With("edge-tool-missing", Tool{ID: "nft", Present: false}),
		deb.With("edge-tool-group-writable", Tool{ID: "nft", Present: true, Path: "/usr/sbin/nft", Version: "1.1.3",
			Unsafe: "its folder is group writable"}),
		otherInit(deb),
		edgeDevices(deb),
	)
}

// edgeDevices is the Debian column with the edge devices of F-04d 4.15 plugged in (a USB tether,
// a cdc_ether dongle, a PCI NIC without a driver). I-06's guest has none of them, so they are
// not part of the debian-13 profile itself.
func edgeDevices(deb Profile) Profile {
	p := deb.With("edge-uplink-devices", Tool{ID: "ip", Present: true, Version: "iproute2-6.15.0"})
	p.Source = deb.Source + "; devices: F-04d 4.15 edge devices (fixture values in the kernel's sysfs form)"
	p.Devices = EdgeDevices()
	return p
}

func rpi4() Profile {
	p := openwrt("openwrt-25.12-rpi-4", "Pi 4 OpenWrt (I-05)", "I-05; F-04d 4.12",
		openwrtFacts(owColumn{"6.12.112", "musl 1.2.5", "cfg80211 + brcmfmac (FullMAC), no mac80211", "package",
			"kmod-wireguard (feed)", "bcm2835_wdt built in"}))
	p.Facts[FactNetMgr] = "netifd (no WAN by default)"
	p.Facts[FactHostapd] = "wpad-basic-mbedtls (links)"
	p.Facts[FactIw] = "6.17"
	p.Facts[FactSeccomp] = "y / y, DT cgroup_disable=memory"
	p = p.With(p.Name, Tool{ID: "iw", Present: true, Version: "6.17"})
	p = p.With(p.Name, Tool{ID: "hostapd", Present: true, Version: "wpad-basic-mbedtls (links)"})
	return p.With(p.Name, Tool{ID: "wpa_supplicant", Present: true, Version: "wpad-basic-mbedtls (links)"})
}

// debian is I-06 build B (amd64): section 7 tools, tzdata 2026c-0+deb13u1 (section 10).
func debian() Profile {
	return Profile{
		Name: "debian-13", Column: "Debian 13.7 (I-06)", Source: "I-06 sections 7 and 10 (build B); F-04d 4.12",
		Init: "systemd",
		Facts: map[string]string{
			FactKernel: "6.12.107", FactInit: "systemd 257", FactLibc: "glibc 2.41", FactNft: "m / 1.1.3",
			FactIP: "iproute2 6.15.0", FactWifiMods: "in-kernel modules", FactHwsim: "module, 2 radios in guest",
			FactLandlock: "active", FactWatchdog: "iTCO_wdt in guest, /dev/watchdog", FactPkg: "apt 3.0.3",
			FactVar: "persistent", FactFirewall: "nftables.service disabled (flushes when used)",
			FactNetMgr: "ifupdown (idle), networkd disabled", FactNetTools: "ethtool 6.14.2 (B), iproute2 tc/ss; no iptables",
			FactHostapd: "2.10 (B)", FactIw: "6.9 (B)", FactPppd: "2.5.2 (B)", FactDnsmasq: "2.91 dnsmasq-base (no unit)",
			FactDHCP: "dhcpcd-base", FactWG: "module", FactBonding: "m / m / m", FactSeccomp: "y / y",
		},
		Tools: []Tool{
			{ID: "systemctl", Present: true, Version: "systemd 257 (257.13-1~deb13u1)"},
			{ID: "nft", Present: true, Version: "1.1.3"},
			{ID: "dnsmasq", Present: true, Version: "2.91 (dnsmasq-base, no unit)"},
			{ID: "hostapd", Present: true, Version: "2.10"},
			{ID: "wpa_supplicant", Present: true, Version: "2.10"},
			{ID: "iw", Present: true, Version: "6.9"},
			{ID: "pppd", Present: true, Version: "2.5.2"},
			{ID: "ip", Present: true, Version: "iproute2-6.15.0"},
			{ID: "tc", Present: true, Version: "iproute2-6.15.0"},
			{ID: "ethtool", Present: true, Version: "6.14.2"},
			{ID: "dhcpcd", Present: true, Version: "dhcpcd-base 1:10.1.0-11+deb13u4"},
			{ID: "procd", Present: false},
			{ID: "apt", Present: true, Version: "3.0.3"},
		},
		ZoneDB:      clock.ZoneDB{Present: true, Path: "/usr/share/zoneinfo", Version: "2026c", Kind: "tzif"},
		ZoneDBKnown: true,
	}
}

// alpine is I-07 at boot (28 packages; F-04d 4.12 column). Its zone database is not determined:
// tzdata is on the media, the record does not say it is installed.
func alpine() Profile {
	return Profile{
		Name: "alpine-3.24", Column: "Alpine 3.24.4 (I-07)", Source: "I-07 section 7 (at boot); F-04d 4.12",
		Init: "openrc",
		Facts: map[string]string{
			FactKernel: "6.18.60 (lts x86-64, rpi arm64)", FactInit: "BusyBox init + OpenRC 0.63.2; mdev, no udev",
			FactLibc: "musl 1.2.6", FactNft: "m / 1.1.6 (package, not installed)",
			FactFirewall: "none by default; nftables service (if installed) flushes the whole ruleset on start, reload, restart, stop",
			FactNetMgr:   "ifupdown-ng 0.13.0 (networking in no runlevel on a fresh boot); no NetworkManager",
			FactIP:       "BusyBox applet; iproute2 7.0.0 as a package",
			FactNetTools: "packages (ethtool 7.0, iproute2 tc/ss, iptables 1.8.13), none installed",
			FactWifiMods: "m / m", FactHwsim: "m, 2 radios in guest", FactHostapd: "2.11 (package) / 2.11 (on media)",
			FactIw: "6.17", FactPppd: "2.5.3 (pppoe.so)", FactDnsmasq: "2.92 (package)",
			FactDHCP: "BusyBox udhcpc; dhcpcd 10.5.2 on media", FactWG: "m (wireguard-tools package)",
			FactBonding: "m / m / m", FactLandlock: "active on x86-64; not set on the Pi kernel",
			FactSeccomp:  "y / y, cgroups not mounted at boot",
			FactWatchdog: "softdog, iTCO_wdt, i6300esb (x86-64); bcm2835_wdt built in (Pi)",
			FactPkg:      "apk-tools 3.0.9 (Alpine)", FactVar: "RAM in diskless mode; on disk with setup-disk -m data",
		},
		Tools: []Tool{
			{ID: "rc-service", Present: true, Version: "openrc 0.63.2"},
			{ID: "nft", Present: false},
			{ID: "ip", Present: true, Path: "/sbin/ip", Version: "BusyBox applet"},
			{ID: "udhcpc", Present: true, Version: "BusyBox"},
			{ID: "systemctl", Present: false},
			{ID: "procd", Present: false},
		},
	}
}

// otherInit is a Debian profile whose init system is none of the three NMB supports.
func otherInit(deb Profile) Profile {
	p := deb.With("edge-other-init", Tool{ID: "systemctl", Present: false})
	p.Init = "runit"
	p.Facts[FactInit] = "runit (edge case: not systemd, OpenRC or procd)"
	return p
}
