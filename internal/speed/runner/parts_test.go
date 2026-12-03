package runner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"nmb/internal/config/speedconf"
	"nmb/internal/ipc"
	"nmb/internal/netx"
	"nmb/internal/speed/budget"
)

// M04A-R5: the lock hands over in order and is read without being taken.
func TestLockOrder(t *testing.T) {
	var l lock
	if !l.tryAcquire(1) || l.tryAcquire(2) {
		t.Fatal("tryAcquire")
	}
	w2, err := l.enqueue(2)
	if err != nil || w2 == nil {
		t.Fatal(err)
	}
	w3, _ := l.enqueue(3)
	if held, n := l.state(); held != 1 || n != 2 {
		t.Fatalf("state %d %d", held, n)
	}
	l.release(1)
	select {
	case <-w2.ready:
	default:
		t.Fatal("2 not handed the lock")
	}
	select {
	case <-w3.ready:
		t.Fatal("3 before 2 released")
	default:
	}
	l.release(3) // not the holder: nothing
	if held, _ := l.state(); held != 2 {
		t.Fatalf("held %d", held)
	}
	l.release(2)
	l.release(3)
	if held, n := l.state(); held != 0 || n != 0 || !l.tryAcquire(4) {
		t.Fatalf("free: %d %d", held, n)
	}
}

func call(t *testing.T, h ipc.Handler, args string) (any, error) {
	t.Helper()
	return h(context.Background(), &ipc.Request{Args: json.RawMessage(args)})
}

func specsOf(verbs []ipc.Verb) []ipc.Spec {
	out := make([]ipc.Spec, 0, len(verbs))
	for i, v := range verbs {
		if v.Name != verbNames[i] {
			return nil
		}
		out = append(out, v.Spec)
	}
	return out
}

// M04A-R4, R6: the three verbs: a run, its job, a stop; refusals carry their reason.
func TestVerbs(t *testing.T) {
	f := newFixture(t)
	verbs := f.r.Verbs(ipc.Callers{Components: []string{"priv"}})
	if len(verbs) != len(verbNames) || ipc.ValidateSpecs(specsOf(verbs)) != nil {
		t.Fatalf("verbs %+v", verbs)
	}
	run, job, stop := verbs[0].Handle, verbs[1].Handle, verbs[2].Handle
	res, err := call(t, run, `{}`)
	if err != nil || res.(RunAnswer).JobID != 1 {
		t.Fatalf("run %v %v", res, err)
	}
	f.waitJob(1)
	res, err = call(t, job, `{"job_id":1}`)
	if v, ok := res.(JobView); err != nil || !ok || v.Outcome != "ok" || v.Class != "person" || len(v.Rows) != 1 {
		t.Errorf("job %+v %v", res, err)
	}
	for _, bad := range []string{`{"job_id":0}`, `{"job_id":99}`, `{"job_id":1,"x":1}`} {
		if _, err := call(t, job, bad); err == nil {
			t.Errorf("job %s answered", bad)
		}
	}
	checkStopAndRefusal(t, f, stop, run)
}

// checkStopAndRefusal: a stop with nothing running is idle; a run with no server is refused
// with its reason.
func checkStopAndRefusal(t *testing.T, f *fixture, stop, run ipc.Handler) {
	t.Helper()
	if res, err := call(t, stop, ``); err != nil || res.(StopAnswer).State != "idle" {
		t.Errorf("stop %v %v", res, err)
	}
	f.edit(func(c *speedconf.Settings) { c.Iperf.TargetHost = "" })
	_, err := call(t, run, ``)
	var e *ipc.Error
	if !errors.As(err, &e) || e.Code != ipc.CodeRefused || e.Reason() != RefusedNotConfigured {
		t.Errorf("not configured: %v", err)
	}
}

// D6, round 2 M2: the link's class and whether it is metered, from its sysfs files.
//
//nmb:allow-long one line per link of the fixture
func TestSysLinksFacts(t *testing.T) {
	root := t.TempDir()
	net := filepath.Join(root, "net")
	write := func(path, text string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// link NAME with its own uevent, and a device (a folder below a USB device folder holding
	// idVendor, reached through the link "device", as sysfs has it) when dev is not "".
	link := func(name, own, dev, vendor string) {
		write(filepath.Join(net, name, "uevent"), "INTERFACE="+name+"\n"+own)
		if dev == "" {
			return
		}
		usb := filepath.Join(root, "usb", name)
		write(filepath.Join(usb, "1-1:1.0", "uevent"), dev)
		if vendor != "" {
			write(filepath.Join(usb, "idVendor"), vendor+"\n")
		}
		if err := os.Symlink(filepath.Join(usb, "1-1:1.0"), filepath.Join(net, name, "device")); err != nil {
			t.Fatal(err)
		}
	}
	link("wan", "", "DEVTYPE=platform\nDRIVER=ag71xx\n", "")
	link("wlan0", "DEVTYPE=wlan\n", "", "")
	link("bond0", "DEVTYPE=bond\n", "", "")
	link("wwan0", "DEVTYPE=wwan\n", "DRIVER=qmi_wwan\n", "")
	link("usb0", "", "DEVTYPE=usb_interface\nDRIVER=rndis_host\n", "")
	link("eth1", "", "DEVTYPE=usb_interface\nDRIVER=cdc_ether\n", "0bda")
	link("eth2", "", "DEVTYPE=usb_interface\nDRIVER=cdc_ether\n", "12d1")
	link("eth3", "", "DEVTYPE=usb_interface\nDRIVER=r8152\n", "0bda")
	// PPP units as the kernel shows them (round 3 M2): DEVTYPE=ppp, type 512, no device link,
	// whether over Ethernet, ATM or a modem's tty
	for _, n := range []string{"ppp0", "3g-wan", "pppoe-wan", "pppoa-wan", "ppp-wan", "ppp7"} {
		link(n, "DEVTYPE=ppp\n", "", "")
		write(filepath.Join(net, n, "type"), "512\n")
	}
	link("tun0", "", "", "") // a PPP unit under another name (type 512): metered
	write(filepath.Join(net, "tun0", "type"), "512\n")
	link("br-lan", "DEVTYPE=bridge\n", "", "")
	write(filepath.Join(net, "br-lan", "type"), "1\n")
	l := SysLinks{Src: netx.Sources{ClassNet: net}}
	for name, want := range map[string]budget.Facts{
		"wan": {Class: budget.ClassWired}, "wlan0": {Class: budget.ClassWifi}, "bond0": {Class: budget.ClassLAG},
		"wwan0": {Class: budget.ClassUSB, Metered: true}, "usb0": {Class: budget.ClassUSB, Metered: true},
		"eth1": {Class: budget.ClassWired}, "eth2": {Class: budget.ClassUSB, Metered: true}, "eth3": {Class: budget.ClassWired},
		"ppp0": {Class: budget.ClassWired, Metered: true}, "3g-wan": {Class: budget.ClassUSB, Metered: true},
		"pppoe-wan": {Class: budget.ClassWired}, "pppoa-wan": {Class: budget.ClassWired},
		"ppp-wan": {Class: budget.ClassWired, Metered: true}, "ppp7": {Class: budget.ClassWired, Metered: true},
		"tun0": {Class: budget.ClassWired, Metered: true}, "br-lan": {Class: budget.ClassWired},
	} {
		if got, err := l.Facts(name); err != nil || got != want {
			t.Errorf("%s: %+v %v, want %+v", name, got, err, want)
		}
	}
	for _, bad := range []string{"gone", "../x", ""} {
		if _, err := l.Facts(bad); err == nil {
			t.Errorf("%q has facts", bad)
		}
	}
}

// D5: the default route's link and the counter, through netx.
func TestSysLinksRouteAndBytes(t *testing.T) {
	root := t.TempDir()
	route := filepath.Join(root, "route")
	_ = os.WriteFile(route, []byte("Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\nwan0\t00000000\t0102A8C0\t0003\t0\t0\t0\t00000000\t0\t0\t0\n"), 0o600)
	st := filepath.Join(root, "net", "wan0", "statistics")
	_ = os.MkdirAll(st, 0o750)
	_ = os.WriteFile(filepath.Join(st, "rx_bytes"), []byte("100\n"), 0o600)
	_ = os.WriteFile(filepath.Join(st, "tx_bytes"), []byte("23\n"), 0o600)
	l := SysLinks{Src: netx.Sources{Route: route, Route6: filepath.Join(root, "none"), ClassNet: filepath.Join(root, "net")}}
	if link, err := l.Route(4); err != nil || link != "wan0" {
		t.Errorf("route %q %v", link, err)
	}
	if _, err := l.Route(6); err == nil {
		t.Error("an IPv6 route from a missing table")
	}
	if b, err := l.Bytes("wan0"); err != nil || b != 123 {
		t.Errorf("bytes %d %v", b, err)
	}
	if _, err := l.Bytes("lo"); err == nil {
		t.Error("bytes of a missing link")
	}
}
