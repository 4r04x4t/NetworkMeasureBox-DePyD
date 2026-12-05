//go:build !router

package llmbundle

import (
	"context"
	"fmt"
	"path"
	"strconv"
	"strings"
)

// The files section 1 reads (each bounded by fileMax).
const (
	pathUptime    = "/proc/uptime"
	pathLoad      = "/proc/loadavg"
	pathMem       = "/proc/meminfo"
	pathStat      = "/proc/stat"
	pathCPUInfo   = "/proc/cpuinfo"
	pathOSRelease = "/etc/os-release"
	pathKernel    = "/proc/sys/kernel/osrelease"
	pathKernelVer = "/proc/sys/kernel/version"
	pathTCPCC     = "/proc/sys/net/ipv4/tcp_congestion_control"
	pathDTModel   = "/proc/device-tree/model"
	pathDMIModel  = "/sys/class/dmi/id/product_name"
	pathTemp      = "/sys/class/thermal/thermal_zone0/temp"
	pathFreq      = "/sys/devices/system/cpu/cpu0/cpufreq/scaling_cur_freq"
	// pathThrottled is the Raspberry Pi firmware driver's register (what vcgencmd get_throttled
	// prints), read without the tool.
	pathThrottled = "/sys/devices/platform/soc/soc:firmware/get_throttled"
	// hwmonNames are the kernel's sensor devices' names; rpiVolt is the Pi's voltage sensor.
	hwmonNames = "/sys/class/hwmon/hwmon*/name"
	rpiVolt    = "rpi_volt"
	gib        = 1 << 30
)

// readText is one file as trimmed text; false when it cannot be read.
func readText(f Files, path string) (string, bool) {
	b, err := f.Read(path, fileMax)
	if err != nil {
		return "", false
	}
	s := strings.TrimSpace(strings.ReplaceAll(string(b), "\x00", ""))
	return s, s != ""
}

// orNA is a value or "N/A".
func orNA(s string, ok bool) string {
	if !ok {
		return "N/A"
	}
	return s
}

// readWith reads a file and gives it to a parser.
func readWith(f Files, path string, parse func([]byte) (string, bool)) (string, bool) {
	b, err := f.Read(path, fileMax)
	if err != nil {
		return "", false
	}
	return parse(b)
}

func writeSystem(_ context.Context, in *input) ([]string, error) {
	f := in.d.Files
	model := hardwareModel(f)
	soc, pi := socOf(model)
	if !pi {
		soc = orNA(readWith(f, pathCPUInfo, cpuModel))
	}
	kernel, _ := readText(f, pathKernel)
	kver, _ := readText(f, pathKernelVer)
	out := []string{deploymentLine(in), currentSetupLine(in),
		"- **TCP Congestion Control**: " + code(orNA(readText(f, pathTCPCC))),
		"- **OS / Distribution**: " + orNA(readWith(f, pathOSRelease, osName)),
		"- **Kernel Version**: " + code(kernel) + " (" + flat(kver) + ")",
		fmt.Sprintf("- **Architecture**: %s (%d-bit userland) | **SoC**: %s", code(orDefault(in.d.Arch, "N/A")), strconv.IntSize, code(soc)),
		"- **Hardware Model**: " + orNA(model, model != ""),
		"- **Raspberry Pi Hardware**: " + map[bool]string{true: "Yes", false: "No (Generic PC / Server / VM)"}[pi],
		"- **System Uptime**: " + orNA(readWith(f, pathUptime, uptimeText)),
		"- **CPU Load Average**: " + code(orNA(readWith(f, pathLoad, loadText))),
		milliLine(f, "CPU Temperature", pathTemp, "%.1f °C"),
		milliLine(f, "CPU Frequency", pathFreq, "%.0f MHz"),
		storageLine(f)}
	out = append(out, throttleLines(f)...)
	return append(out, memLine(f)), nil
}

// hardwareModel is the device tree's model, else the DMI product name.
func hardwareModel(f Files) string {
	if m, ok := readText(f, pathDTModel); ok {
		return m
	}
	m, _ := readText(f, pathDMIModel)
	return m
}

// milliLine is a sysfs value in thousandths, or N/A.
func milliLine(f Files, name, path, format string) string {
	b, err := f.Read(path, fileMax)
	if err != nil {
		return "- **" + name + "**: N/A"
	}
	v, ok := milliValue(b)
	if !ok {
		return "- **" + name + "**: N/A"
	}
	return "- **" + name + "**: " + code(fmt.Sprintf(format, v))
}

// storageLine is the root file system's free space and the iowait share since boot.
func storageLine(f Files) string {
	disk := "N/A"
	if total, free, err := f.Disk(); err == nil && total > 0 {
		disk = fmt.Sprintf("%s / %s (%.1f%% free)", code(fmt.Sprintf("%.1f GB", float64(free)/gib)),
			code(fmt.Sprintf("%.1f GB", float64(total)/gib)), float64(free)/float64(total)*100)
	}
	wait := "N/A"
	if b, err := f.Read(pathStat, fileMax); err == nil {
		if v, ok := iowaitPct(b); ok {
			wait = code(fmt.Sprintf("%.2f%%", v))
		}
	}
	return "- **Storage**: Data (`/var`) Free: " + disk + " | `%iowait` since boot: " + wait +
		" | Kernel storage I/O errors: not available (reading the kernel log needs a capability the daemon does not hold)"
}

// throttleLines is the Raspberry Pi's throttled register, when the firmware driver has it; else
// the kernel's rpi_volt sensor (Ubuntu's kernels), which says only whether the voltage is low now.
func throttleLines(f Files) []string {
	b, err := f.Read(pathThrottled, fileMax)
	if err != nil {
		return voltLines(f)
	}
	v, flags, ok := throttled(b)
	if !ok {
		return nil
	}
	state := "🟢 All Clear (No under-voltage or thermal throttling detected)"
	if len(flags) > 0 {
		state = "🔴 Throttling Detected: " + strings.Join(flags, "; ")
	}
	return []string{fmt.Sprintf("- **Raspberry Pi Throttling Register**: `0x%x` — **%s**", v, state)}
}

// voltLines read the alarm of the hwmon device named rpi_volt; nothing when there is none.
func voltLines(f Files) []string {
	names, _ := f.Glob(hwmonNames)
	for _, n := range names {
		if v, ok := readText(f, n); !ok || v != rpiVolt {
			continue
		}
		alarm, ok := readText(f, path.Join(path.Dir(n), "in0_lcrit_alarm"))
		state := map[string]string{"0": "🟢 no under-voltage now", "1": "🔴 Under-voltage currently detected"}[alarm]
		if !ok || state == "" {
			return nil
		}
		return []string{"- **Raspberry Pi Under-Voltage Sensor** (`rpi_volt`): **" + state + "** (this kernel offers no firmware " +
			"throttling register, so earlier under-voltage and thermal throttling cannot be read)"}
	}
	return nil
}

func memLine(f Files) string {
	b, err := f.Read(pathMem, fileMax)
	if err != nil {
		return "- **Memory**: N/A"
	}
	m := memInfo(b)
	get := func(k string) string {
		if v, ok := m[k]; ok {
			return v
		}
		return "N/A"
	}
	return "- **Memory**: Total " + get("MemTotal") + " | Available " + get("MemAvailable")
}
