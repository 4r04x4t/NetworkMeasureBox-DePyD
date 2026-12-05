//go:build !router

package maint

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type fakeSys struct {
	vals      map[string]string
	failWrite string
	restarts  []string
	writes    []string
	later     int64 // seconds added to the clock
	removed   []string
	failRm    string
	resets    []string
}

func (f *fakeSys) RemoveFile(p string) error {
	if p == f.failRm {
		return errors.New("remove")
	}
	f.removed = append(f.removed, p)
	return nil
}
func (f *fakeSys) ResetRestart(u string) error { f.resets = append(f.resets, u); return nil }

func (f *fakeSys) Services() []Service {
	return []Service{{Unit: "nmb-netd.service", Loaded: true, Active: "active"}, {Unit: "nmb-bot.service", Loaded: true, Active: "failed"}}
}
func (f *fakeSys) Restart(u string) error { f.restarts = append(f.restarts, u); return nil }
func (f *fakeSys) Disks() []Disk          { return []Disk{{Path: "/", FreeMiB: 100, FreePct: 5}} }
func (f *fakeSys) TimeSync() string       { return "yes" }
func (f *fakeSys) DNS() string            { return "ok" }
func (f *fakeSys) ReadSysctl(k string) (string, error) {
	if v, ok := f.vals[k]; ok {
		return v, nil
	}
	return "", errors.New("no key")
}
func (f *fakeSys) WriteSysctl(k, v string) error {
	if k == f.failWrite {
		return errors.New("write")
	}
	f.writes = append(f.writes, k+"="+v)
	f.vals[k] = v
	return nil
}
func (f *fakeSys) Drivers() Drivers {
	return Drivers{MissingFirmware: []string{"iwlwifi-x.ucode"}, Unbound: []Device{}}
}
func (f *fakeSys) Now() int64 { return 1000 + f.later }

type memStore struct {
	backup map[string]string
	st     Status
}

func (m *memStore) LoadBackup() (map[string]string, bool) {
	if len(m.backup) == 0 {
		return nil, false
	}
	c := map[string]string{}
	for k, v := range m.backup {
		c[k] = v
	}
	return c, true
}
func (m *memStore) SaveBackup(b map[string]string) error { m.backup = b; return nil }
func (m *memStore) ClearBackup() error                   { m.backup = nil; return nil }
func (m *memStore) LoadStatus() Status                   { return m.st }
func (m *memStore) SaveStatus(s Status) error            { m.st = s; return nil }

func bed() (*fakeSys, *memStore, *Applier) {
	f := &fakeSys{vals: map[string]string{"net.core.rmem_max": "212992", "net.ipv4.tcp_congestion_control": "cubic"}}
	s := &memStore{}
	return f, s, &Applier{Sys: f, Store: s}
}

func TestParseWantClosed(t *testing.T) {
	bad := []string{
		`{"id":"0123456789abcdef","action":"restart","unit":"nmbd.service"}`,
		`{"id":"0123456789abcdef","action":"restart","unit":"ssh.service"}`,
		`{"id":"0123456789abcdef","action":"shell"}`,
		`{"id":"0123456789ABCDEF","action":"audit"}`,
		`{"id":"0123456789abcdef","action":"audit","unit":"nmb-bot.service"}`,
		`{"id":"0123456789abcdef","action":"audit","x":1}`,
		`{"id":"0123456789abcdef","action":"audit"}{}`,
		`{"id":"0123456789abcdef","action":"sysctl_apply","sysctl":{"kernel.modprobe":"/tmp/x"}}`,
		`{"id":"0123456789abcdef","action":"sysctl_apply","sysctl":{"net.core.rmem_max":"1"}}`,
		`{"id":"0123456789abcdef","action":"sysctl_apply","sysctl":{"net.core.rmem_max":"0300000"}}`,
		`{"id":"0123456789abcdef","action":"sysctl_apply","sysctl":{"net.ipv4.tcp_rmem":"4096 8192"}}`,
		`{"id":"0123456789abcdef","action":"sysctl_apply","sysctl":{"net.ipv4.tcp_rmem":"8192 4096 65536"}}`,
		`{"id":"0123456789abcdef","action":"sysctl_apply","sysctl":{"net.core.default_qdisc":"fq\n"}}`,
		`{"id":"0123456789abcdef","action":"sysctl_apply","sysctl":{}}`,
		strings.Repeat(" ", WantMax+1),
	}
	for _, b := range bad {
		if _, err := ParseWant([]byte(b)); err == nil {
			t.Errorf("taken: %q", b)
		}
	}
	good := []string{
		`{"id":"0123456789abcdef","action":"audit"}`,
		`{"id":"0123456789abcdef","action":"restart","unit":"nmb-bot.service"}`,
		`{"id":"0123456789abcdef","action":"sysctl_apply","sysctl":{"net.ipv4.tcp_rmem":"4096 131072 33554432","net.core.default_qdisc":"fq"}}`,
		`{"id":"0123456789abcdef","action":"sysctl_revert"}`,
	}
	for _, b := range good {
		if _, err := ParseWant([]byte(b)); err != nil {
			t.Errorf("refused: %s", b)
		}
	}
	for k, v := range Measuring() {
		if CheckSysctl(map[string]string{k: v}) != nil {
			t.Errorf("proposal outside the list: %s=%s", k, v)
		}
	}
	if ProcPath("kernel.core_pattern") != "" || ProcPath("net.core.rmem_max") != "/proc/sys/net/core/rmem_max" {
		t.Fatal("proc path")
	}
}

// Apply keeps the first value, a second apply does not overwrite the backup, revert puts back
// the base's values and drops the backup; a second revert is refused.
func TestApplyRevert(t *testing.T) {
	f, s, a := bed()
	st := a.Run([]byte(`{"id":"0123456789abcdef","action":"sysctl_apply","sysctl":{"net.core.rmem_max":"33554432","net.ipv4.tcp_congestion_control":"bbr"}}`))
	if st.LastResult != "done" || f.vals["net.core.rmem_max"] != "33554432" || s.backup["net.core.rmem_max"] != "212992" {
		t.Fatalf("%+v %v %v", st, f.vals, s.backup)
	}
	a.Run([]byte(`{"id":"1123456789abcdef","action":"sysctl_apply","sysctl":{"net.core.rmem_max":"16777216"}}`))
	if s.backup["net.core.rmem_max"] != "212992" {
		t.Fatalf("backup overwritten: %v", s.backup)
	}
	st = a.Run([]byte(`{"id":"2123456789abcdef","action":"sysctl_revert"}`))
	if st.LastResult != "done" || f.vals["net.core.rmem_max"] != "212992" || f.vals["net.ipv4.tcp_congestion_control"] != "cubic" || s.backup != nil {
		t.Fatalf("%+v %v %v", st, f.vals, s.backup)
	}
	if st = a.Run([]byte(`{"id":"3123456789abcdef","action":"sysctl_revert"}`)); st.Reason != ReasonNoBackup {
		t.Fatalf("%+v", st)
	}
}

// A failed write puts back what this request changed.
func TestApplyFailRollsBack(t *testing.T) {
	f, _, a := bed()
	f.failWrite = "net.ipv4.tcp_congestion_control"
	st := a.Run([]byte(`{"id":"0123456789abcdef","action":"sysctl_apply","sysctl":{"net.core.rmem_max":"33554432","net.ipv4.tcp_congestion_control":"bbr"}}`))
	if st.LastResult != "failed" || f.vals["net.core.rmem_max"] != "212992" {
		t.Fatalf("%+v %v", st, f.vals)
	}
}

// The same request bytes are handled once (the path unit may fire again); a bad request is
// refused and nothing is done; the audit runs every time.
func TestOnceAndRefused(t *testing.T) {
	f, _, a := bed()
	req := []byte(`{"id":"0123456789abcdef","action":"restart","unit":"nmb-bot.service"}`)
	a.Run(req)
	a.Run(req)
	if len(f.restarts) != 1 {
		t.Fatalf("%v", f.restarts)
	}
	st := a.Run([]byte(`{"id":"0123456789abcdef","action":"restart","unit":"sshd.service"}`))
	if st.LastResult != "refused" || len(f.restarts) != 1 || st.Checked != 1000 || len(st.Services) != 2 {
		t.Fatalf("%+v", st)
	}
	if st.Sysctl.Current["net.core.rmem_max"] != "212992" {
		t.Fatalf("%v", st.Sysctl.Current)
	}
}

func TestMissingFirmware(t *testing.T) {
	log := []byte("x\nbluetooth hci0: Direct firmware load for brcm/BCM4345C0.hcd failed with error -2\n" +
		"iwlwifi 0000:00:14.3: firmware: failed to load iwlwifi-ty-a0.ucode (-2)\n" +
		"Direct firmware load for ../../etc/shadow failed\nDirect firmware load for brcm/BCM4345C0.hcd failed\n")
	got := MissingFirmware(log)
	if strings.Join(got, ",") != "brcm/BCM4345C0.hcd,iwlwifi-ty-a0.ucode" {
		t.Fatalf("%v", got)
	}
	if ModaliasOK("pci:v 1") || !ModaliasOK("usb:v0BDAp8179d0000dc00dsc00dp00icFFiscFFipFFin00") {
		t.Fatal("modalias")
	}
}

func TestSelftest(t *testing.T) {
	_, s, a := bed()
	a.Run(nil)
	lines := Selftest(context.Background(), SelftestDeps{Daemon: func(context.Context) error { return nil },
		Status: func() (Status, error) { return s.st, nil }, Now: func() int64 { return 1100 }})
	var sb strings.Builder
	code := WriteReport(&sb, lines)
	out := sb.String()
	for _, want := range []string{"PASS daemon", "FAIL service nmb-bot.service failed", "WARN disk / free_pct=5", "PASS time_sync yes", "PASS dns ok", "WARN firmware missing=1"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if code != 1 {
		t.Fatalf("exit %d", code)
	}
	lines = Selftest(context.Background(), SelftestDeps{Daemon: func(context.Context) error { return errors.New("x") },
		Status: func() (Status, error) { return Status{}, errors.New("none") }, Now: func() int64 { return 0 }})
	if lines[0].Verdict != Fail || lines[1].Verdict != Skip {
		t.Fatalf("%v", lines)
	}
}

func FuzzParseWant(f *testing.F) {
	f.Add([]byte(`{"id":"0123456789abcdef","action":"sysctl_apply","sysctl":{"net.core.rmem_max":"33554432"}}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		w, err := ParseWant(b)
		if err != nil {
			return
		}
		if w.Action == ActRestart && !UnitAllowed(w.Unit) || CheckSysctl(w.Sysctl) != nil {
			t.Fatalf("taken outside the lists: %+v", w)
		}
		for k, v := range w.Sysctl {
			if ProcPath(k) == "" || strings.ContainsAny(v, "\n\x00/") {
				t.Fatalf("%q=%q", k, v)
			}
		}
	})
}

// BOTP slice 3: systemd's MemoryCurrent and CPUUsageNSec; "[not set]", UINT64_MAX ("infinity")
// and anything not a plain decimal are absent, never 0.
func TestServiceFigures(t *testing.T) {
	s := ServiceOf("nmb-bot.service", ParseShow([]byte("LoadState=loaded\nActiveState=active\nMemoryCurrent=5242880\nCPUUsageNSec=1200000000\n")))
	if !s.Loaded || s.Active != "active" || s.MemBytes == nil || *s.MemBytes != 5242880 || s.CPUNs == nil || *s.CPUNs != 1200000000 {
		t.Fatalf("%+v", s)
	}
	for _, v := range []string{"", "[not set]", "18446744073709551615", "18446744073709551616", "-1", "1e9", "12 ", "99999999999999999999"} {
		if Figure(v) != nil {
			t.Errorf("%q gave a figure", v)
		}
	}
	if s := ServiceOf("nmb-wg.service", ParseShow([]byte("ActiveState=Weird State\n"))); s.Active != "unknown" || s.MemBytes != nil {
		t.Fatalf("%+v", s)
	}
}

func FuzzFigure(f *testing.F) {
	for _, s := range []string{"0", "18446744073709551614", "[not set]"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if v := Figure(s); v != nil && *v == 1<<64-1 {
			t.Fatal("infinity passed")
		}
	})
}
