//go:build !router

package llmbundle

import (
	"bufio"
	"bytes"
	"fmt"
	"strconv"
	"strings"
)

// Pure readers of the kernel's text files; each takes the bytes and never fails the bundle: a
// file it cannot read gives false.

// uptimeText is /proc/uptime as "Xh Ym Zs".
func uptimeText(b []byte) (string, bool) {
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return "", false
	}
	s, err := strconv.ParseFloat(f[0], 64)
	if err != nil || s < 0 || s > 1e10 {
		return "", false
	}
	n := int64(s)
	return fmt.Sprintf("%dh %dm %ds", n/3600, n%3600/60, n%60), true
}

// loadText is /proc/loadavg as Python wrote it.
func loadText(b []byte) (string, bool) {
	f := strings.Fields(string(b))
	if len(f) < 4 {
		return "", false
	}
	return fmt.Sprintf("1m: %s, 5m: %s, 15m: %s (Tasks: %s)", f[0], f[1], f[2], f[3]), true
}

// memInfo is the MemTotal and MemAvailable lines of /proc/meminfo.
func memInfo(b []byte) map[string]string {
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if ok && (k == "MemTotal" || k == "MemAvailable" || k == "MemFree") {
			out[k] = strings.TrimSpace(v)
		}
	}
	return out
}

// milliValue is a sysfs number in thousandths (temperature in m°C, frequency in kHz).
func milliValue(b []byte) (float64, bool) {
	v, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0, false
	}
	return float64(v) / 1000, true
}

// iowaitPct is the share of iowait in the "cpu" line of /proc/stat since boot.
func iowaitPct(b []byte) (float64, bool) {
	line, _, _ := strings.Cut(string(b), "\n")
	f := strings.Fields(line)
	if len(f) < 6 || f[0] != "cpu" {
		return 0, false
	}
	var total, wait uint64
	for i, s := range f[1:] {
		v, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return 0, false
		}
		total += v
		if i == 4 {
			wait = v
		}
	}
	if total == 0 {
		return 0, false
	}
	return float64(wait) / float64(total) * 100, true
}

// cpuModel is the first "model name" or "Hardware" value of /proc/cpuinfo.
func cpuModel(b []byte) (string, bool) {
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		k = strings.ToLower(strings.TrimSpace(k))
		if ok && (k == "model name" || k == "hardware") && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v), true
		}
	}
	return "", false
}

// osName is PRETTY_NAME of os-release.
func osName(b []byte) (string, bool) {
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "PRETTY_NAME="); ok {
			return strings.Trim(v, `"'`), true
		}
	}
	return "", false
}

// socOf is the SoC of a Raspberry Pi model line (Python's table); false for other boards.
func socOf(model string) (string, bool) {
	for _, s := range []struct{ key, soc string }{
		{"Raspberry Pi 5", "Broadcom BCM2712 (Quad-core Cortex-A76 @ 2.40GHz)"},
		{"Raspberry Pi 4", "Broadcom BCM2711 (Quad-core Cortex-A72 @ 1.80GHz)"},
		{"Raspberry Pi 3", "Broadcom BCM2837 (Quad-core Cortex-A53 @ 1.40GHz)"},
		{"Raspberry Pi", "Broadcom BCM SoC"},
	} {
		if strings.Contains(model, s.key) {
			return s.soc, true
		}
	}
	return "", false
}

// throttleBits are the bits of the firmware's throttled register (vcgencmd get_throttled).
func throttleBits() []throttleBit {
	return []throttleBit{
		{0, "Under-voltage currently detected"}, {1, "Arm frequency currently capped"},
		{2, "Currently throttled (thermal)"}, {3, "Soft temperature limit currently active"},
		{16, "Under-voltage has occurred previously"}, {17, "Arm frequency capping has occurred previously"},
		{18, "Throttling has occurred previously"}, {19, "Soft temperature limit has occurred previously"},
	}
}

type throttleBit struct {
	bit  uint
	text string
}

// throttled reads the register (hex, with or without 0x) and names its set bits.
func throttled(b []byte) (uint64, []string, bool) {
	s := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(string(b))), "0x")
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return 0, nil, false
	}
	var flags []string
	for _, t := range throttleBits() {
		if v&(1<<t.bit) != 0 {
			flags = append(flags, t.text)
		}
	}
	return v, flags, true
}
