//go:build !router

package llmbundle

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// Section 4.1 (Python's _get_wifi_phy_telemetry with iw and iwconfig): the Wi-Fi links' newest
// sample from the box's Wi-Fi sampler (signal, rates, frequency) and the kernel's wireless
// counters (/proc/net/wireless: retries, missed beacons). Python's guest Wi-Fi isolation probe
// has no native counterpart; the section says so.

const pathWireless = "/proc/net/wireless"

// WifiSample is one stored Wi-Fi sample (nil not measured).
type WifiSample struct {
	TS                      int64
	Iface                   string
	SignalDBm               int64
	TxKbps, RxKbps, FreqMHz *int64
}

// wirelessRow is one link's line of /proc/net/wireless.
type wirelessRow struct {
	retry, missed uint64
}

// wirelessCounters reads /proc/net/wireless: "iface: status link level noise nwid crypt frag retry misc beacon".
func wirelessCounters(b []byte) map[string]wirelessRow {
	const fields, retryAt, beaconAt = 10, 7, 9
	out := map[string]wirelessRow{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		name, rest, ok := strings.Cut(sc.Text(), ":")
		f := strings.Fields(rest)
		if !ok || len(f) < fields || !validIface(strings.TrimSpace(name)) {
			continue
		}
		r, err1 := strconv.ParseUint(f[retryAt], 10, 64)
		m, err2 := strconv.ParseUint(f[beaconAt], 10, 64)
		if err1 == nil && err2 == nil {
			out[strings.TrimSpace(name)] = wirelessRow{r, m}
		}
	}
	return out
}

func kbps(v *int64) string {
	if v == nil {
		return notMeasured
	}
	return fmt.Sprintf("%.1f Mb/s", float64(*v)/1000)
}

// newestWifi is each link's newest sample.
func newestWifi(s []WifiSample) map[string]WifiSample {
	out := map[string]WifiSample{}
	for _, w := range s {
		if o, ok := out[w.Iface]; !ok || w.TS >= o.TS {
			out[w.Iface] = w
		}
	}
	return out
}

func writeWifi(_ context.Context, in *input) ([]string, error) {
	var counters map[string]wirelessRow
	if b, err := in.d.Files.Read(pathWireless, fileMax); err == nil {
		counters = wirelessCounters(b)
	}
	newest := newestWifi(in.hist.Wifi)
	out := []string{"- **Guest Wi-Fi isolation probe**: not applicable (the native build has no guest Wi-Fi client probe)"}
	if len(newest) == 0 && len(counters) == 0 {
		return append(out, "- No Wi-Fi link was sampled in the past 24 hours and the kernel lists none."), nil
	}
	for _, name := range slices.Sorted(maps.Keys(newest)) {
		w := newest[name]
		out = append(out, fmt.Sprintf("- **%s** (sample of %s UTC): RSSI %s | Frequency %s | TX Rate %s | RX Rate %s",
			code(name), utcMinute(w.TS), code(fmt.Sprintf("%d dBm", w.SignalDBm)), freqText(w.FreqMHz), kbps(w.TxKbps), kbps(w.RxKbps)))
	}
	for _, name := range slices.Sorted(maps.Keys(counters)) {
		c := counters[name]
		out = append(out, fmt.Sprintf("- **%s** kernel counters: TX Retries `%d` | Missed Beacons `%d`", code(name), c.retry, c.missed))
	}
	return out, nil
}

// freqText is the frequency with its channel and DFS mark (Python's chan_str).
func freqText(f *int64) string {
	if f == nil {
		return notMeasured
	}
	ch, dfs := channelOf(*f)
	if ch == 0 {
		return code(fmt.Sprintf("%d MHz", *f))
	}
	return code(fmt.Sprintf("%d MHz, channel %d%s", *f, ch, dfs))
}

// channelOf is the 2.4 and 5 GHz channel of a frequency; 0 for other bands.
func channelOf(mhz int64) (int64, string) {
	const dfsLow, dfsHigh = 52, 144
	switch {
	case mhz == 2484:
		return 14, ""
	case mhz >= 2412 && mhz <= 2472:
		return (mhz - 2407) / 5, ""
	case mhz >= 5160 && mhz <= 5885:
		ch := (mhz - 5000) / 5
		if ch >= dfsLow && ch <= dfsHigh {
			return ch, ", DFS"
		}
		return ch, ""
	}
	return 0, ""
}
