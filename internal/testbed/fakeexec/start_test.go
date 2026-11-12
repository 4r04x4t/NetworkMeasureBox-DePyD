package fakeexec

import (
	"context"
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"

	"nmb/internal/testbed/host"
	"nmb/platform"
)

// dnsmasqRow is a made-up registry row for the start checks.
func dnsmasqRow() Daemon {
	return Daemon{User: "nmb-dhcp", Group: "nmb-dhcp", Caps: []string{"CAP_NET_BIND_SERVICE", "CAP_NET_RAW"},
		Files: []string{"dnsmasq-lease-pipe"}}
}

// startAnswer records dnsmasq as started with these arguments (made up, as the registry row).
func startAnswer() Response {
	return Response{Source: "made up: a start the test bed's own tests need", Tool: "dnsmasq",
		Args: []string{"--keep-in-foreground"}, Behaviour: BehaviourStarted}
}

// namedFile is a descriptor with the name a caller gives it (os.NewFile on a duplicated pipe
// end), as the registry names descriptors.
func namedFile(t *testing.T, name string) *os.File {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
	fd, err := syscall.Dup(int(w.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	f := os.NewFile(uintptr(fd), name)
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// O-F04-455, O-F04-383: a start that passes every check reaches the Starter with the checked
// call; the process comes from the Starter.
func TestStartHandsCheckedCallToStarter(t *testing.T) {
	var got Call
	starter := func(_ context.Context, c Call, _ platform.StartOpts) (platform.Process, error) {
		got = c
		return platform.Process{Pidfd: 7, Pid: 4242}, nil // made up: no process exists in this test
	}
	r := New(t, profile(t, "openwrt-25.12-x86-64"), []Response{startAnswer()},
		WithDaemon("dnsmasq", dnsmasqRow()), WithStarter(starter), WithAllowedEnv("dnsmasq", "TZ"))
	opts := platform.StartOpts{User: "nmb-dhcp", Group: "nmb-dhcp", Caps: []string{"CAP_NET_RAW"},
		ExtraFiles: []*os.File{namedFile(t, "dnsmasq-lease-pipe")}, Env: []string{"TZ=UTC"}}
	p, err := r.Start(context.Background(), "dnsmasq", []string{"--keep-in-foreground"}, opts)
	if err != nil || p.Pid != 4242 {
		t.Fatalf("process %+v err %v", p, err)
	}
	if !got.Start || got.Tool != "dnsmasq" || strings.Join(got.Env, " ") != "LANG=C TZ=UTC" || !got.StdinClosed {
		t.Fatalf("starter got %+v", got)
	}
}

// O-F04-455: options the registry does not allow are refused before anything starts, as the
// real runner refuses them: another user, a capability or a descriptor the row does not name, a
// tool without a row.
func TestStartChecksRegistry(t *testing.T) {
	started := false
	starter := func(context.Context, Call, platform.StartOpts) (platform.Process, error) {
		started = true
		return platform.Process{}, nil
	}
	r := New(t, profile(t, "openwrt-25.12-x86-64"), []Response{startAnswer()},
		WithDaemon("dnsmasq", dnsmasqRow()), WithStarter(starter))
	base := platform.StartOpts{User: "nmb-dhcp", Group: "nmb-dhcp"}
	bad := map[string]platform.StartOpts{
		"other user":       {User: "root", Group: "nmb-dhcp"},
		"other group":      {User: "nmb-dhcp", Group: "root"},
		"capability":       {User: "nmb-dhcp", Group: "nmb-dhcp", Caps: []string{"CAP_SYS_ADMIN"}},
		"descriptor":       {User: "nmb-dhcp", Group: "nmb-dhcp", ExtraFiles: []*os.File{namedFile(t, "other")}},
		"nil descriptor":   {User: "nmb-dhcp", Group: "nmb-dhcp", ExtraFiles: []*os.File{nil}},
		"environment":      {User: "nmb-dhcp", Group: "nmb-dhcp", Env: []string{"LD_PRELOAD=x"}},
		"LANG is always C": {User: "nmb-dhcp", Group: "nmb-dhcp", Env: []string{"LANG=de_DE"}},
	}
	for name, opts := range bad {
		if _, err := r.Start(context.Background(), "dnsmasq", []string{"--keep-in-foreground"}, opts); code(err) != CodeInvalid {
			t.Errorf("%s: %v, want invalid", name, err)
		}
	}
	if _, err := r.Start(context.Background(), "nft", nil, base); code(err) != CodeInvalid {
		t.Errorf("a tool without a registry row: %v", err)
	}
	if started {
		t.Fatal("a refused start reached the Starter")
	}
}

// A start of a tool the profile lacks is unsupported, with the tool named.
func TestStartMissingToolUnsupported(t *testing.T) {
	r := New(t, profile(t, "openwrt-25.12-x86-64"), nil, WithDaemon("hostapd", Daemon{User: "u", Group: "g"}))
	_, err := r.Start(context.Background(), "hostapd", nil, platform.StartOpts{User: "u", Group: "g"})
	var e *platform.Error
	if !errors.As(err, &e) || e.Code != CodeUnsupported || e.Needs != "hostapd" {
		t.Fatalf("err %v", err)
	}
}

// An unrecorded start, a Run of a recorded start, and a start without a Starter fail the test.
func TestUnrecordedOrUnstartableStartFails(t *testing.T) {
	opts := platform.StartOpts{User: "nmb-dhcp", Group: "nmb-dhcp"}
	cases := map[string]func(tb testing.TB) error{
		"unknown arguments": func(tb testing.TB) error {
			r := New(tb, profile(t, "openwrt-25.12-x86-64"), []Response{startAnswer()}, WithDaemon("dnsmasq", dnsmasqRow()))
			_, err := r.Start(context.Background(), "dnsmasq", []string{"--no-daemon"}, opts)
			return err
		},
		"run of a start": func(tb testing.TB) error {
			r := New(tb, profile(t, "openwrt-25.12-x86-64"), []Response{startAnswer()})
			_, err := r.Run(context.Background(), "dnsmasq", []string{"--keep-in-foreground"}, RunOpts{})
			return err
		},
		"no starter": func(tb testing.TB) error {
			r := New(tb, profile(t, "openwrt-25.12-x86-64"), []Response{startAnswer()}, WithDaemon("dnsmasq", dnsmasqRow()))
			_, err := r.Start(context.Background(), "dnsmasq", []string{"--keep-in-foreground"}, opts)
			return err
		},
	}
	for name, run := range cases {
		rec := host.NewRecorder(t)
		var err error
		rec.Run(func(tb testing.TB) { err = run(tb) })
		if !rec.Failed() || code(err) != CodeInternal {
			t.Errorf("%s: failed %v, err %v", name, rec.Failed(), err)
		}
	}
}

// A start with a context that is already done is refused: a passed deadline is timeout, a
// cancellation is context.Canceled.
func TestStartDoneContextRefused(t *testing.T) {
	r := New(t, profile(t, "openwrt-25.12-x86-64"), []Response{startAnswer()}, WithDaemon("dnsmasq", dnsmasqRow()),
		WithStarter(func(context.Context, Call, platform.StartOpts) (platform.Process, error) {
			t.Error("a start with a done context reached the Starter")
			return platform.Process{}, nil
		}))
	opts := platform.StartOpts{User: "nmb-dhcp", Group: "nmb-dhcp"}
	ctx, c := fakeDeadline(t, 1)
	c.Advance(1)
	if _, err := r.Start(ctx, "dnsmasq", []string{"--keep-in-foreground"}, opts); code(err) != CodeTimeout {
		t.Errorf("expired: %v", err)
	}
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.Start(cctx, "dnsmasq", []string{"--keep-in-foreground"}, opts); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

// Catalogue row 6 (REQ-RM-1167, KF-0047): the Python Wi-Fi tests needed hostapd and iw on the PC
// and ran the real ip. Here a sample access-point check gets no tool of the PC: an unrecorded
// call fails the test, and a tool the base lacks is unsupported, as on the base itself.
func TestCatalogue06UnrecordedToolRefused(t *testing.T) {
	apCheck := func(ctx context.Context, r platform.Runner) []error {
		var errs []error
		for _, call := range [][]string{{"iw", "dev"}, {"ip", "link", "show"}} {
			_, err := r.Run(ctx, platform.ToolID(call[0]), call[1:], platform.RunOpts{})
			errs = append(errs, err)
		}
		return errs
	}
	rec := host.NewRecorder(t)
	var errs []error
	rec.Run(func(tb testing.TB) { errs = apCheck(context.Background(), New(tb, profile(t, "debian-13"), nil)) })
	if !rec.Failed() || code(errs[0]) != CodeInternal || code(errs[1]) != CodeInternal {
		t.Fatalf("unrecorded calls on Debian: failed %v, errors %v", rec.Failed(), errs)
	}
	rec = host.NewRecorder(t)
	rec.Run(func(tb testing.TB) {
		errs = apCheck(context.Background(), New(tb, profile(t, "openwrt-25.12-x86-64"), nil))
	})
	if code(errs[0]) != CodeUnsupported || code(errs[1]) != CodeInternal || !rec.Failed() {
		t.Fatalf("on OpenWrt: iw (not in the base, I-01 section 7) %v, unrecorded ip %v", errs[0], errs[1])
	}
}

// The armv8 BusyBox answer is what the image's own binary printed: usage on stderr, exit 1.
func TestRecordedBusyBoxUsage(t *testing.T) {
	r := New(t, profile(t, "openwrt-25.12-armsr-v8"), recorded(t, "openwrt-armv8"))
	res, err := r.Run(context.Background(), "ip", []string{"-br", "addr"}, RunOpts{})
	if err != nil || res.ExitCode != 1 || len(res.Stdout) != 0 ||
		!strings.HasPrefix(string(res.Stderr), "BusyBox v1.37.0 (") || !strings.Contains(string(res.Stderr), "\nUsage: ip ") {
		t.Fatalf("res %+v err %v", res, err)
	}
}
