//go:build !router

package llmbundle

import (
	"context"
	"errors"
	"io/fs"
	"net/netip"
	"nmb/internal/netd/geoip"
	"path"
	"slices"
	"testing"
	"time"

	"nmb/internal/speedstore"
	fakeclock "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/reserved"
)

func TestMain(m *testing.M) { host.Main(m) }

// memFiles is a file system of fixed texts.
type memFiles struct {
	files       map[string]string
	total, free uint64
}

func (m memFiles) Read(p string, max int) ([]byte, error) {
	s, ok := m.files[p]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return []byte(s[:min(len(s), max)]), nil
}

func (m memFiles) Glob(pattern string) ([]string, error) {
	var out []string
	for k := range m.files {
		if ok, _ := path.Match(pattern, k); ok {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out, nil
}

func (m memFiles) Disk() (uint64, uint64, error) {
	if m.total == 0 {
		return 0, 0, errors.New("no disk")
	}
	return m.total, m.free, nil
}

var t0 = time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

func p64(v int64) *int64       { return &v }
func pf(v float64) *float64    { return &v }
func ps(v string) *string      { return &v }
func at(d time.Duration) int64 { return t0.Add(-d).UnixMilli() }

// Addresses of the fixtures (all reserved).
var (
	gwAddr     = netip.MustParseAddr("192.168.1.1")
	boxAddr    = netip.MustParsePrefix("192.168.1.20/24")
	wifiAddr   = netip.MustParsePrefix("192.168.1.21/24")
	publicAddr = reserved.IPv4(reserved.BlockInternet, 77)
	hopISP     = reserved.IPv4(reserved.BlockISP, 1)
)

// boxFiles are a Raspberry Pi 4's files.
func boxFiles() memFiles {
	return memFiles{total: 32 << 30, free: 20 << 30, files: map[string]string{
		pathUptime: "93784.12 300.0\n", pathLoad: "0.10 0.20 0.30 1/200 999\n",
		pathMem:     "MemTotal:        3884000 kB\nMemFree:  100 kB\nMemAvailable:    2884000 kB\n",
		pathStat:    "cpu  100 0 100 700 100 0 0 0 0 0\ncpu0 1 2 3\n",
		pathCPUInfo: "processor\t: 0\nmodel name\t: ARMv8 Processor rev 3 (v8l)\n", pathOSRelease: "NAME=Ubuntu\nPRETTY_NAME=\"Ubuntu 26.04 LTS\"\n",
		pathKernel: "6.17.0-1004-raspi\n", pathKernelVer: "#4-Ubuntu SMP PREEMPT\n", pathTCPCC: "cubic\n",
		pathDTModel: "Raspberry Pi 4 Model B Rev 1.5\x00", pathTemp: "48650\n", pathFreq: "1800000\n", pathThrottled: "50005\n",
		pathResolv:      "nameserver 127.0.0.53\noptions edns0\n",
		pathARPIgnore:   "0\n",
		pathARPAnnounce: "0\n",
		pathRoute4: "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n" +
			"eth0\t00000000\t0101A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n" +
			"eth0\t0001A8C0\t00000000\t0001\t0\t0\t100\t00FFFFFF\t0\t0\t0\n",
		pathRoute6: "20010db8000000000000000000000000 20 00000000000000000000000000000000 00 00000000000000000000000000000000 00000100 00000001 00000000 00000001 eth0\n",
		pathWireless: "Inter-| sta-|   Quality        |   Discarded packets               | Missed | WE\n" +
			" face | tus | link level noise |  nwid  crypt   frag  retry   misc | beacon | 22\n" +
			" wlan0: 0000   70.  -40.  -256        0      0      0      12      0        3        0\n",
		"/sys/class/net/eth0/speed": "1000\n", "/sys/class/net/eth0/duplex": "full\n", "/sys/class/net/eth0/operstate": "up\n",
		"/sys/class/net/eth0/carrier": "1\n", "/sys/class/net/eth0/mtu": "1500\n", "/sys/class/net/eth0/carrier_changes": "3\n",
		"/sys/class/net/eth0/type": "1\n", "/sys/class/net/eth0/address": reserved.MAC(1, 2, 3) + "\n",
		"/sys/class/net/eth0/statistics/rx_packets": "1000\n", "/sys/class/net/eth0/statistics/rx_errors": "0\n",
		"/sys/class/net/eth0/statistics/rx_crc_errors": "0\n", "/sys/class/net/eth0/statistics/tx_packets": "900\n",
		"/sys/class/net/eth0/queues/rx-0/rps_cpus": "0\n", "/sys/class/net/eth0/queues/tx-0/xps_cpus": "f\n",
		"/sys/class/net/wlan0/type": "1\n", "/sys/class/net/wlan0/phy80211/name": "phy0\n", "/sys/class/net/wlan0/operstate": "up\n",
		"/sys/class/net/lo/type": "772\n",
	}}
}

func boxLinks() []Link {
	return []Link{{Name: "lo", Index: 1, MTU: 65536, Up: true, Addrs: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/8")}},
		{Name: "eth0", Index: 2, MTU: 1500, Up: true, Addrs: []netip.Prefix{boxAddr, netip.PrefixFrom(reserved.IPv6(1, 20), 64)}},
		{Name: "wlan0", Index: 3, MTU: 1500, Up: true, Addrs: []netip.Prefix{wifiAddr}}}
}

// lostRun is n lost samples every 500 ms from start.
func lostRun(start int64, n int) []int64 {
	out := make([]int64, n)
	for i := range out {
		out[i] = start + int64(i)*defaultIntervalMs
	}
	return out
}

func boxHistory() History {
	gw, pub := Target{1, gwAddr.String(), "Gateway", roleGateway}, Target{2, hopISP.String(), "Hop", roleISPHop}
	dns := Target{3, "9.9.9.9", "Quad9", "Public DNS"}
	h := History{Targets: []Target{dns, pub, gw}, ActiveMode: "standalone", Visibility: "router",
		Lost:       map[int64][]int64{1: lostRun(at(2*time.Hour), 30)},
		OwnActions: []Span{{Start: at(2*time.Hour) - 1000, End: at(2*time.Hour) + 20_000}},
		Outages:    []Span{{Start: at(5 * time.Hour), End: at(5*time.Hour) + 60_000}},
		Events: []Event{{TS: at(time.Hour), Severity: "warn", Source: "probe", Kind: "link_down", Detail: "eth0 | carrier lost\nagain"},
			{TS: at(2 * time.Hour), Severity: "info", Source: "nmbd", Kind: "own_action_start", Detail: "mode change"}},
		Setups: []SetupRow{{TS: at(48 * time.Hour), Mode: "standalone", Iface: "eth0", Uplink: "ethernet", ISPPath: "behind_router", Source: "recorded"}},
		Wifi:   []WifiSample{{TS: at(time.Minute), Iface: "wlan0", SignalDBm: -61, TxKbps: p64(144_400), FreqMHz: p64(5180)}}}
	for i := range 60 {
		ts := at(time.Duration(i+1) * time.Minute)
		h.Minutes = append(h.Minutes, Minute{Target: 1, TS: ts, Sent: 120, Lost: 0, RTTMin: p64(400), RTTAvg: p64(600), RTTMax: p64(2100)},
			Minute{Target: 3, TS: ts, Sent: 120, Lost: 0, RTTMin: p64(9000), RTTAvg: p64(11000), RTTMax: p64(30000)})
	}
	h.Minutes = append(h.Minutes, Minute{Target: 1, TS: at(2 * time.Hour), Sent: 120, Lost: 30, RTTAvg: p64(700)})
	h.Speeds = boxSpeeds()
	return h
}

func boxSpeeds() []speedstore.Row {
	raw := `{"measurement_cpu":{"peak_cpu_pct":61,"single_core_max_pct":97,"single_core_name":"cpu2"}}`
	return []speedstore.Row{
		{TS: at(5 * time.Hour), Engine: "ookla", Trigger: "schedule", Status: "ok", DownBps: p64(480_000_000), UpBps: p64(48_000_000), PingUs: p64(9000)},
		{TS: at(3 * time.Hour), Engine: "librespeed", Trigger: "schedule", Status: "error", Error: ps("timeout")},
		{TS: at(2 * time.Hour), Engine: "iperf3", Trigger: "manual", Status: "ok", DownBps: p64(940_000_000), ServerHost: ps("192.168.1.30:5201")},
		{TS: at(time.Hour), Engine: "ookla", Trigger: "manual", Status: "ok", DownBps: p64(500_000_000), UpBps: p64(50_000_000),
			PingUs: p64(8000), JitterUs: p64(500), BufferbloatGrade: ps("B"), BufferbloatDeltaMs: pf(22.5), DownLoadedLatMs: pf(30.5),
			ClientIP: ps(publicAddr.String()), ServerName: ps("Example ISP"), ServerLocation: ps("Budapest, HU"), ServerHost: ps(reserved.Host("speed") + ":8080"),
			RawJSON: ps(raw), BoxMode: ps("standalone"), UplinkKind: ps("ethernet"), ISPPath: ps("behind_router"), SetupSource: ps("recorded")},
	}
}

// Planted values that must never appear in a bundle.
const (
	plantA    = "tok_Zq8Lw2Rk9Vx4Ny7Pm3Ts"
	plantB    = "Qx7vZk2Wj9Lp4Rt8"
	plantSSID = "Zyqv-Wkxj-7731"
	plantChat = "123456789"
)

func boxSettings() Settings {
	root := "[system]\nbox_id = nmb-7f3a\n\n[network]\nmode = auto\ndns_mode = auto\n\n[telegram]\nbot_token = " + plantA +
		"\nallowed_chat_ids = " + plantChat + "\n\n# owner note with the password " + plantB +
		"\n[isp]\ncontract_down_mbps = 500\ncontract_up_mbps = 50\n\n[wifi]\nssid = " + plantSSID + "\npassword = " + plantB +
		"\n  continued-secret-line\n[probe]\nping_interval_ms = 500\n"
	class := map[string]string{"telegram.bot_token": classSecret, "wifi.ssid": classPersonal, "wifi.password": classSecret,
		"isp.contract_down_mbps": "plain", "system.box_id": "plain"}
	return Settings{Root: root, Override: "[web]\nlanguage = en\n", Class: func(k string) (string, bool) {
		c, ok := class[k]
		return c, ok
	}}
}

// boxProbes answer at once with fixed results.
func boxProbes() Probes {
	busy := false
	return Probes{
		MTR: func(_ context.Context, dst netip.Addr) (MTRResult, error) {
			return MTRResult{Target: dst, Cycles: 10, Hops: []MTRHop{
				{N: 1, Addr: gwAddr, Sent: 10, Last: 0.6, Avg: 0.6, Best: 0.5, Worst: 0.9, SDev: 0.1},
				{N: 2, Addr: hopISP, Sent: 10, Lost: 1, Last: 4, Avg: 4.2, Best: 3.9, Worst: 5, SDev: 0.3},
				{N: 3, Sent: 10, Lost: 10},
				{N: 4, Addr: dst, Sent: 10, Last: 9, Avg: 9.1, Best: 8.8, Worst: 9.9, SDev: 0.2}}}, nil
		},
		PMTU: func(context.Context, netip.Addr) (PMTUResult, error) {
			return PMTUResult{PMTU: 1492, Evidence: PMTUFragNeed}, nil
		},
		STUN: func(context.Context) (STUNResult, error) {
			return STUNResult{Mapped: netip.AddrPortFrom(publicAddr, 40000), Server: "stun.cloudflare.com:3478", Mapping: "endpoint-independent"}, nil
		},
		DNS: func(_ context.Context, s netip.Addr) (DNSAnswer, error) {
			if s == gwAddr {
				return DNSAnswer{}, errors.New("i/o timeout")
			}
			return DNSAnswer{Cold: 12 * time.Millisecond, Warm: 3 * time.Millisecond, AD: s.String() != "8.8.8.8", Answers: 2}, nil
		},
		Intercept: func(context.Context) (bool, error) { return false, nil },
		Busy:      func() bool { return busy },
	}
}

func boxDeps(t testing.TB) Deps {
	t.Helper()
	return Deps{Clock: fakeclock.New(t0, time.UTC), Files: boxFiles(), Version: "v0.9.0-test", Arch: "arm64",
		History:  func(context.Context, int64, int64) (History, error) { return boxHistory(), nil },
		Settings: func(context.Context) (Settings, error) { return boxSettings(), nil },
		Links:    func() ([]Link, error) { return boxLinks(), nil },
		Geo: func(context.Context) (geoip.Info, error) {
			return geoip.Info{IP: "198.51.100.77", CountryCode: "HU", City: "Szeged", Org: "AS64500 Example ISP"}, nil
		},
		Reg: func(context.Context) (geoip.Reg, error) { return geoip.Reg{Country: "00", Rule: "DFS-UNSET"}, nil },
		Services: func(context.Context) map[string]string {
			return map[string]string{"nmbd": "active", "nmb-netd": "active"}
		},
		Warnings: func(context.Context) []string {
			return []string{"nmbd warn probe_late target 3 late by 120 ms", "nmbd warn probe_late target 1 late by 80 ms", "netd error dhcp_fail"}
		},
		Devices: func(context.Context) ([]Device, error) {
			return []Device{{IP: "192.168.1.30", MAC: reserved.MAC(9, 9, 9), Vendor: "Example Corp", Name: "laptop", Link: "eth0"},
				{IP: "fe80::1", MAC: reserved.MAC(9, 9, 9), Link: "eth0"}}, nil
		},
		Trace: func(context.Context) (TraceRun, bool) {
			return TraceRun{Target: reserved.Host("trace"), Address: publicAddr.String(), Started: at(30 * time.Minute),
				Hops: []TraceHop{{N: 1, IP: gwAddr.String(), Type: "lan", RTTms: []float64{0.5, 0.6}, Sent: 3, Lost: 1}, {N: 2, Type: "timeout", Sent: 3, Lost: 3}}}, true
		},
		Probes: boxProbes()}
}

// newInput gathers the fixtures as Make does.
func newInput(t testing.TB, fresh bool) *input {
	t.Helper()
	d := boxDeps(t)
	b, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	return b.gather(context.Background(), Options{Fresh: fresh})
}
