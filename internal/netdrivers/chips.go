package netdrivers

// chips are Python's KNOWN_CHIPSETS (netd/drivers.py), keyed vendor:device.
func chips() map[string]string {
	return map[string]string{
		"10ec:8168": "Realtek RTL8168/8111 Gigabit Ethernet",
		"10ec:8169": "Realtek RTL8169 Gigabit Ethernet",
		"10ec:8161": "Realtek RTL8111G/H Gigabit Ethernet",
		"10ec:8125": "Realtek RTL8125 2.5GbE",
		"10ec:8126": "Realtek RTL8126 5GbE",
		"10ec:3000": "Realtek RTL8125B 2.5GbE",
		"10ec:b822": "Realtek RTL8822BE 802.11ac",
		"10ec:c821": "Realtek RTL8821CE 802.11ac",
		"10ec:c852": "Realtek RTL8852AE Wi-Fi 6",
		"8086:15f2": "Intel I225-V 2.5GbE",
		"8086:15f3": "Intel I225-LM 2.5GbE",
		"8086:125b": "Intel I226-V 2.5GbE",
		"8086:125c": "Intel I226-LM 2.5GbE",
		"8086:125d": "Intel I226-IT 2.5GbE",
		"8086:1539": "Intel I211 Gigabit",
		"8086:1533": "Intel I210 Gigabit",
		"8086:15b7": "Intel I219-V Gigabit",
		"8086:15b8": "Intel I219-LM Gigabit",
		"8086:10d3": "Intel 82574L Gigabit",
		"8086:1528": "Intel X540 10GbE",
		"8086:1563": "Intel X550 10GbE",
		"8086:2723": "Intel Wi-Fi 6 AX200",
		"8086:2725": "Intel Wi-Fi 6E AX210",
		"8086:7a70": "Intel Wi-Fi 7 BE200",
		"14e4:1687": "Broadcom BCM57786 Gigabit",
		"14e4:165f": "Broadcom BCM5720 Gigabit",
		"1d6a:d107": "Aquantia AQC107 10GbE",
		"1d6a:07b1": "Marvell AQC113 10GbE",
		"1d6a:11b1": "Marvell AQC113C 10GbE",
		"14c3:7961": "MediaTek MT7921 Wi-Fi 6",
		"14c3:7922": "MediaTek MT7922 Wi-Fi 6E",
		"14c3:7902": "MediaTek MT7902",
		"168c:003e": "Qualcomm Atheros QCA6174 802.11ac",
		"168c:0042": "Qualcomm Atheros QCA9377 802.11ac",
		"0bda:8153": "Realtek RTL8153 USB Gigabit Ethernet",
		"0bda:8152": "Realtek RTL8152 USB Fast Ethernet",
		"0b95:1790": "ASIX AX88179 USB Gigabit Ethernet",
	}
}

// Chip is the known chipset of vendor and device ids; "" when not known.
func Chip(vendor, device string) string {
	if vendor == "" || device == "" {
		return ""
	}
	return chips()[vendor+":"+device]
}
