//go:build !router

package llmbundle

import (
	"context"
	"encoding/binary"
	"net/netip"
	"strings"
	"testing"
	"time"

	"nmb/internal/config/ini"
	"nmb/internal/ownaction/spans"
	"nmb/internal/testbed/reserved"
	"nmb/internal/trace"
)

func joined(t *testing.T, f func(context.Context, *input) ([]string, error), in *input) string {
	t.Helper()
	l, err := f(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(l, "\n")
}

func TestSystemSection(t *testing.T) {
	s := joined(t, writeSystem, newInput(t, false))
	for _, w := range []string{"Ubuntu 26.04 LTS", "BCM2711", "26h 3m 4s", "48.6 °C", "1800 MHz", "0x50005", "62.5% free", "Available 2884000 kB"} {
		if !strings.Contains(s, w) {
			t.Fatalf("missing %q in\n%s", w, s)
		}
	}
	in := newInput(t, false)
	in.d.Files = memFiles{files: map[string]string{}}
	if s := joined(t, writeSystem, in); strings.Count(s, "N/A") < 5 || strings.Contains(s, "Throttling") {
		t.Fatalf("an empty box claimed values:\n%s", s)
	}
}

func TestPHYCounters(t *testing.T) {
	in := newInput(t, false)
	f := in.d.Files.(memFiles)
	f.files["/sys/class/net/eth0/statistics/rx_crc_errors"] = "7\n"
	if s := joined(t, writePHY, in); !strings.Contains(s, "7 CRC errors") || !strings.Contains(s, noEthtool) {
		t.Fatalf("%s", s)
	}
	in.hist.Setups, in.routes.defaultLink = nil, "../etc"
	if _, err := writePHY(context.Background(), in); err != errNoIface {
		t.Fatalf("a bad interface name was read: %v", err)
	}
}

func TestMultihome(t *testing.T) {
	in := newInput(t, false)
	if s := joined(t, writeMultihome, in); !strings.Contains(s, "Multi-homing Warning") {
		t.Fatal(s)
	}
	in.links[2].Addrs = []netip.Prefix{netip.MustParsePrefix("10.9.0.2/24")}
	if s := joined(t, writeMultihome, in); !strings.Contains(s, "🟢 Clean") {
		t.Fatal(s)
	}
}

func TestRoutes(t *testing.T) {
	r := readRoutes(boxFiles())
	if r.defaultLink != "eth0" || r.gateway4 != gwAddr || len(r.lines) != 3 || r.lines[0] != "default via 192.168.1.1 dev eth0 metric 100" {
		t.Fatalf("%+v", r)
	}
	if onesOf([]byte{255, 255, 240, 0}) != 20 {
		t.Fatal("mask")
	}
}

func TestSetupPeriods(t *testing.T) {
	a := SetupRow{TS: 0, Mode: "standalone", Uplink: "ethernet", ISPPath: "behind_router"}
	b := a
	b.TS = 1000
	c := SetupRow{TS: 200_000, Mode: "mode_a", Uplink: "pppoe", ISPPath: "direct_pppoe"}
	ps := setupPeriods([]SetupRow{a, b, c}, 500, 400_000)
	if len(ps) != 2 || ps[0].start != 500 || ps[0].end != 200_000 || ps[1].end != 400_000 {
		t.Fatalf("%+v", ps)
	}
	in := newInput(t, false)
	in.hist.ActiveMode = ""
	if !strings.Contains(deploymentLine(in), "unknown (no active mode recorded") {
		t.Fatal(deploymentLine(in))
	}
}

func TestSanitizedConfig(t *testing.T) {
	v := settingsView{class: boxSettings().Class}
	got := strings.Join(v.sanitized("[duckdns]\ndomain = myhome\n[x]\ncustomer_id = 42\napi_key = k\nnote = a | b\n# comment\n"), "\n")
	for _, w := range []string{"domain = [REDACTED_DOMAIN]", "customer_id = [REDACTED_IDENTIFIER]", "api_key = [REDACTED_SECRET]", "note = a | b"} {
		if !strings.Contains(got, w) {
			t.Fatalf("missing %q in %q", w, got)
		}
	}
	if strings.Contains(got, "comment") {
		t.Fatal("a comment was kept")
	}
	// Only schema classes and secret names are needles: a guessed personal key's value is not.
	n := needlesOf(settingsView{root: iniDoc("[a]\nhostname = auto\nsecret = zz9q7w\n"), class: func(string) (string, bool) { return "", false }})
	if len(n) != 1 || n[0].Value != "zz9q7w" {
		t.Fatalf("%+v", n)
	}
}

func TestWifiSection(t *testing.T) {
	in := newInput(t, false)
	in.hist.Wifi = nil
	in.d.Files = memFiles{files: map[string]string{}}
	if s := joined(t, writeWifi, in); !strings.Contains(s, "No Wi-Fi link") {
		t.Fatal(s)
	}
}

func TestSpeedSections(t *testing.T) {
	in := newInput(t, false)
	if r, ok := latestLine(in.hist.Speeds); !ok || r.Engine != "ookla" || r.TS != at(time.Hour) {
		t.Fatalf("latest %+v", r)
	}
	if percentile([]float64{1, 2, 3, 4, 5}, 50) != 3 || percentile([]float64{7}, 95) != 7 {
		t.Fatal("percentile")
	}
	in.hist.Speeds[3].Engine = engineRTR
	if s := bufferbloatLine(in.hist.Speeds[3]); !strings.Contains(s, "not sampled") {
		t.Fatalf("an RTR estimate was shown as measured: %s", s)
	}
	in.hist.Speeds = nil
	if s := joined(t, writeSpeed, in); !strings.Contains(s, "No speedtest") {
		t.Fatal(s)
	}
}

// 2026-11-10: bursts of the box's own actions made 0.85 % loss and the verdict "LOCAL LAN
// FAULT". Explained bursts are left out; the same loss outside them is a fault.
func TestLossPatternExplained(t *testing.T) {
	from, to := at(Window), t0.UnixMilli()
	lost := lostRun(at(2*time.Hour), 40)
	win := spans.Merge([]spans.Span{{Start: at(2*time.Hour) - 1000, End: at(2*time.Hour) + 30_000}})
	p := patternOf(4000, 40, lost, win, from, to, defaultIntervalMs)
	if p.explain != 1 || p.residualPct != 0 || !strings.Contains(p.pattern, "all during") {
		t.Fatalf("%+v", p)
	}
	p = patternOf(4000, 40, lost, nil, from, to, defaultIntervalMs)
	if p.residualPct != 1 || p.maxStreak != 40 || !strings.Contains(p.pattern, "0 of them") {
		t.Fatalf("%+v", p)
	}
	if p := patternOf(100, 95, nil, nil, from, to, defaultIntervalMs); p.maxStreak != 0 || !strings.Contains(p.pattern, "does not answer") {
		t.Fatalf("%+v", p)
	}
	if got := patternText(lossPattern{maxStreak: 1}, 3, 3, defaultIntervalMs); got != "Scattered single drops" {
		t.Fatal(got)
	}
}

func stat(role string, sent int64, residual float64) *targetStats {
	return &targetStats{t: Target{Addr: "192.168.1.1", Role: role}, sent: sent, hasPattern: true, pattern: lossPattern{residualPct: residual}}
}

func TestLossVerdicts(t *testing.T) {
	for _, c := range []struct {
		stats []*targetStats
		want  string
	}{
		{nil, "NO PING DATA"},
		{[]*targetStats{stat(roleGateway, 10, 99)}, "⚪ **THE LOCAL GATEWAY DOES NOT ANSWER"},
		{[]*targetStats{stat(roleGateway, 10, 99), stat("Public DNS", 10, 0)}, "🟡 **THE LOCAL GATEWAY"},
		{[]*targetStats{stat(roleGateway, 10, 2), stat("Public DNS", 10, 0)}, "LOSS INSIDE THE LOCAL NETWORK"},
		{[]*targetStats{stat(roleISPHop, 10, 99), stat("Public DNS", 10, 0)}, "UPSTREAM PRIVATE ROUTER/ONT DOES NOT ANSWER"},
		{[]*targetStats{stat(roleISPHop, 10, 3), stat("Public DNS", 10, 0)}, "LOSS ON THE ACCESS LINE"},
		{[]*targetStats{stat("Public DNS", 10, 3)}, "LOSS BEYOND THE FIRST HOPS"},
		{[]*targetStats{stat("Public DNS", 10, 0.1)}, "NO CHRONIC LOSS"},
	} {
		if got := lossVerdict(c.stats); !strings.Contains(got, c.want) {
			t.Fatalf("want %q got %q", c.want, got)
		}
	}
}

func TestNATVerdict(t *testing.T) {
	pub, other := reserved.IPv4(reserved.BlockInternet, 1), reserved.IPv4(reserved.BlockInternet, 2)
	for _, c := range []struct {
		hop2, gw, mapped, egress netip.Addr
		want                     string
		cg, dbl                  bool
	}{
		{netip.MustParseAddr("100.70.0.1"), gwAddr, pub, pub, "carrier-grade NAT", true, false},
		{netip.MustParseAddr("10.0.0.1"), gwAddr, pub, pub, "Possibly double NAT", false, true},
		{hopISP, gwAddr, pub, other, "Multi-WAN or symmetric", false, false},
		{hopISP, gwAddr, pub, netip.Addr{}, "no sign of a second NAT", false, false},
		{netip.Addr{}, gwAddr, netip.Addr{}, pub, "Not enough data", false, false},
	} {
		v, cg, dbl := natVerdict(c.hop2, c.gw, c.mapped, c.egress)
		if !strings.Contains(v, c.want) || cg != c.cg || dbl != c.dbl {
			t.Fatalf("%v: %q %v %v", c.hop2, v, cg, dbl)
		}
	}
}

// 2026-11: no answer at all is an unknown path MTU, never 1480 and "PPPoE confirmed".
func TestPMTUNote(t *testing.T) {
	if s := pmtuNote(PMTUResult{Evidence: PMTUNoAnswer}, ""); !strings.Contains(s, "unknown") {
		t.Fatal(s)
	}
	if s := pmtuNote(PMTUResult{PMTU: 1492, Evidence: PMTUFragNeed}, "mode_a"); !strings.Contains(s, "PPPoE") || !strings.Contains(s, "This box is the router") {
		t.Fatal(s)
	}
	if s := pmtuNote(PMTUResult{PMTU: 1500, Evidence: PMTUPassed}, ""); !strings.Contains(s, "1500-byte") {
		t.Fatal(s)
	}
}

func TestSTUNParse(t *testing.T) {
	var tx [txIDLen]byte
	copy(tx[:], "abcdefghijkl")
	ip := publicAddr.As4()
	attr := make([]byte, 12)
	binary.BigEndian.PutUint16(attr[0:], attrXorMapped)
	binary.BigEndian.PutUint16(attr[2:], 8)
	attr[5] = familyIPv4
	binary.BigEndian.PutUint16(attr[6:], 40000^(stunMagic>>16))
	binary.BigEndian.PutUint32(attr[8:], binary.BigEndian.Uint32(ip[:])^stunMagic)
	msg := append(stunRequest(tx), attr...)
	binary.BigEndian.PutUint16(msg[0:], stunBindOK)
	binary.BigEndian.PutUint16(msg[2:], 12)
	ap, ok := parseSTUN(msg, tx)
	if !ok || ap != netip.AddrPortFrom(publicAddr, 40000) {
		t.Fatalf("%v %v", ap, ok)
	}
	tx[0] = 'z'
	if _, ok := parseSTUN(msg, tx); ok {
		t.Fatal("another transaction's answer taken")
	}
}

func FuzzSTUN(f *testing.F) {
	var tx [txIDLen]byte
	f.Add(stunRequest(tx))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) >= stunHeader {
			copy(tx[:], b[8:stunHeader])
		}
		_, _ = parseSTUN(b, tx)
	})
}

// path answers by hop limit: the reply of hops[ttl-1]; past the end, nothing.
type fakePath struct{ hops []trace.Reply }

func (p *fakePath) Probe(ctx context.Context, ttl int, _ uint16) (trace.Reply, error) {
	if ttl > len(p.hops) {
		return trace.Reply{}, ctx.Err()
	}
	return p.hops[ttl-1], nil
}
func (*fakePath) Close() error { return nil }

func TestMTR(t *testing.T) {
	dst := netip.MustParseAddr(probeTarget)
	p := &fakePath{hops: []trace.Reply{{Kind: trace.KindTimeExceeded, From: gwAddr, RTT: time.Millisecond},
		{}, {Kind: trace.KindReached, From: dst, RTT: 9 * time.Millisecond}}}
	open := func(string, netip.Addr) (trace.Prober, error) { return p, nil }
	r, err := MTR(context.Background(), open, dst, 5)
	if err != nil || r.Cycles != 5 || len(r.Hops) != 3 || r.Hops[1].Lost != 5 || r.Hops[2].Avg != 9 || r.Hops[0].Addr != gwAddr {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := MTR(context.Background(), func(string, netip.Addr) (trace.Prober, error) { return &fakePath{}, nil }, dst, 5); err != errNoPath {
		t.Fatalf("a silent path gave %v", err)
	}
}

func TestDevicesAndWarnings(t *testing.T) {
	in := newInput(t, false)
	if s := joined(t, writeDevices, in); !strings.Contains(s, "**1**") || !strings.Contains(s, "192.168.1.30, fe80::1") {
		t.Fatal(s)
	}
	if s := joined(t, writeWarnings, in); !strings.HasPrefix(s, "- 2x `nmbd warn probe_late target # late by # ms`") {
		t.Fatal(s)
	}
}

func iniDoc(s string) *ini.Doc { return ini.Parse([]byte(s)) }

// Ubuntu's Pi kernels have no firmware throttling register; the rpi_volt sensor says the voltage now.
func TestVoltSensor(t *testing.T) {
	f := boxFiles()
	delete(f.files, pathThrottled)
	f.files["/sys/class/hwmon/hwmon0/name"] = "cpu_thermal\n"
	f.files["/sys/class/hwmon/hwmon1/name"] = "rpi_volt\n"
	f.files["/sys/class/hwmon/hwmon1/in0_lcrit_alarm"] = "1\n"
	if l := throttleLines(f); len(l) != 1 || !strings.Contains(l[0], "Under-voltage currently detected") {
		t.Fatal(l)
	}
	delete(f.files, "/sys/class/hwmon/hwmon1/in0_lcrit_alarm")
	if l := throttleLines(f); len(l) != 0 {
		t.Fatal(l)
	}
}
