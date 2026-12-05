//go:build !router

package llmbundle

import (
	"strconv"
	"strings"
	"testing"
)

func TestKernelTextReaders(t *testing.T) {
	if s, ok := uptimeText([]byte("93784.12 1.0")); !ok || s != "26h 3m 4s" {
		t.Fatalf("uptime %q %v", s, ok)
	}
	if _, ok := uptimeText([]byte("-5 0")); ok {
		t.Fatal("negative uptime taken")
	}
	if s, ok := loadText([]byte("0.10 0.20 0.30 1/200 9")); !ok || s != "1m: 0.10, 5m: 0.20, 15m: 0.30 (Tasks: 1/200)" {
		t.Fatalf("load %q", s)
	}
	if m := memInfo([]byte("MemTotal: 10 kB\nSwap: 1\nMemAvailable: 4 kB\n")); m["MemTotal"] != "10 kB" || m["MemAvailable"] != "4 kB" || len(m) != 2 {
		t.Fatalf("mem %v", m)
	}
	if v, ok := iowaitPct([]byte("cpu 100 0 100 700 100 0 0\n")); !ok || v != 10 {
		t.Fatalf("iowait %v %v", v, ok)
	}
	if _, ok := iowaitPct([]byte("cpu 0 0 0 0 0\n")); ok {
		t.Fatal("zero total gave a share")
	}
}

func TestReleaseTexts(t *testing.T) {
	if s, _ := cpuModel([]byte("processor : 0\nHardware : BCM2835\n")); s != "BCM2835" {
		t.Fatalf("cpu %q", s)
	}
	if s, _ := osName([]byte("ID=x\nPRETTY_NAME=\"Debian 13\"\n")); s != "Debian 13" {
		t.Fatalf("os %q", s)
	}
	if s, ok := socOf("Raspberry Pi 4 Model B"); !ok || !strings.Contains(s, "BCM2711") {
		t.Fatalf("soc %q", s)
	}
	if _, ok := socOf("Example PC"); ok {
		t.Fatal("a PC named a Pi SoC")
	}
}

// Python's flags table: 0x50005 is under-voltage now and before, and throttling before.
func TestThrottledRegister(t *testing.T) {
	v, flags, ok := throttled([]byte("0x50005\n"))
	if !ok || v != 0x50005 || len(flags) != 4 || flags[0] != "Under-voltage currently detected" {
		t.Fatalf("%x %v %v", v, flags, ok)
	}
	if _, flags, ok := throttled([]byte("0")); !ok || len(flags) != 0 {
		t.Fatalf("clear register %v", flags)
	}
	if _, _, ok := throttled([]byte("zz")); ok {
		t.Fatal("bad register taken")
	}
}

func TestWirelessCounters(t *testing.T) {
	c := wirelessCounters([]byte(boxFiles().files[pathWireless]))
	if got := c["wlan0"]; got.retry != 12 || got.missed != 3 {
		t.Fatalf("%+v", got)
	}
	if len(wirelessCounters([]byte("../x: 1 2 3 4 5 6 7 8 9 10\n"))) != 0 {
		t.Fatal("a bad interface name was taken")
	}
}

func TestChannels(t *testing.T) {
	for mhz, want := range map[int64]string{2412: "1", 2484: "14", 5180: "36", 5500: "100, DFS", 6115: ""} {
		ch, dfs := channelOf(mhz)
		got := ""
		if ch != 0 {
			got = strconv.FormatInt(ch, 10) + dfs
		}
		if got != want {
			t.Fatalf("%d: %q want %q", mhz, got, want)
		}
	}
}

func FuzzKernelTexts(f *testing.F) {
	for _, s := range boxFiles().files {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		_, _ = uptimeText(b)
		_, _ = loadText(b)
		_ = memInfo(b)
		_, _ = iowaitPct(b)
		_, _ = cpuModel(b)
		_, _ = osName(b)
		_, _, _ = throttled(b)
		_ = wirelessCounters(b)
		l, _, _ := routes4(b)
		if len(l) > maxRoutes || len(routes6(b)) > maxRoutes {
			t.Fatal("routes not bounded")
		}
	})
}
