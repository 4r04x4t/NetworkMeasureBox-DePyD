//go:build nmbprobe

package main

import (
	"bytes"
	"encoding/json"
	"nmb/internal/speed/iperf3/fakeserver"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"nmb/internal/sandbox"
)

// runWith is one run with the given arguments, in the state in which nmbd itself refuses.
func runWith(args []string, out, errOut *bytes.Buffer) int {
	return run(args, out, errOut, sandbox.Unsupported)
}

// The trace workload: --once runs the daemon through its start and its clean stop, in a state
// in which nmbd itself refuses (the probe skips sandbox.Require by design), and says so in its
// sandbox_state line. A second run finds the clean marker of the first.
func TestOnceRunsStartAndCleanStop(t *testing.T) {
	root := runRoot(t)
	for run, wantStop := range []string{"clean", "clean"} {
		var out, errOut bytes.Buffer
		if code := runProbe(&out, &errOut, root); code != 0 || errOut.Len() != 0 {
			t.Fatalf("run %d: exit %d, stderr %q", run, code, errOut.String())
		}
		text := out.String()
		for _, want := range []string{`"event":"component_start"`, `"event":"sandbox_state"`, `"state":"unsupported"`, `"event":"component_stop"`} {
			if !strings.Contains(text, want) {
				t.Errorf("run %d: no %s in %s", run, want, text)
			}
		}
		data, err := os.ReadFile(filepath.Join(root, folderName, "run.json")) // #nosec G304 -- a file of the test's own folder
		var marker map[string]any
		if err != nil || json.Unmarshal(data, &marker) != nil || marker["stop"] != wantStop {
			t.Fatalf("run %d: run.json %q, %v", run, data, err)
		}
	}
}

// The trace workload of RT-1043b2: --status runs the daemon with its control socket and the
// status client against it (plain, then JSON), and stops the daemon. The client's answer is
// the daemon's own record, known and in the state ok, in a state in which nmbd itself refuses;
// and a second run finds the first's clean marker, which it can only with a boot id.
func TestStatusRunAsksTheDaemon(t *testing.T) {
	root := runRoot(t)
	for run := 1; run <= 2; run++ {
		var out, errOut bytes.Buffer
		args := []string{"--run-root", root, "--uid", strconv.Itoa(os.Getuid()), "--status"}
		if code := runWith(args, &out, &errOut); code != 0 || errOut.Len() != 0 {
			t.Fatalf("run %d: exit %d, stderr %q, stdout %q", run, code, errOut.String(), out.String())
		}
		text := out.String()
		wantRestart := "last_restart: unknown\n"
		if run == 2 {
			wantRestart = "last_restart: clean\n"
		}
		for _, want := range []string{`"event":"status_listen_ok"`, "\ndaemon: ok\n", "\nprofile: router\n", "\nsandbox: unsupported\n", wantRestart,
			"\nstarts: " + strconv.Itoa(run) + "\n", `{"known":true,"record":{"format":"nmb-status/1","component":"nmbd","state":"ok"`, `"event":"component_stop"`} {
			if !strings.Contains(text, want) {
				t.Errorf("run %d: no %q in %s", run, want, text)
			}
		}
		if strings.Contains(text, "seccomp_default") {
			t.Errorf("run %d: the probe claims a default action nobody saw: %s", run, text)
		}
	}
}

// --once and --status are two runs, not one.
func TestStatusRunTakesNoOnce(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := runWith([]string{"--run-root", runRoot(t), "--uid", "1", "--once", "--status"}, &out, &errOut); code != exitUsage || out.Len() != 0 {
		t.Fatalf("exit %d, stdout %q", code, out.String())
	}
}

// The trace workload of M-01: --probe runs the daemon with its probe on the loopback address
// and stops it cleanly. Where the test's network namespace has no datagram ICMP for the test's
// group (a fresh namespace), the daemon says so with probe_unavailable; otherwise its socket
// opened.
func TestProbeRunPings(t *testing.T) {
	root := runRoot(t)
	var out, errOut bytes.Buffer
	if code := runWith([]string{"--run-root", root, "--uid", strconv.Itoa(os.Getuid()), "--probe"}, &out, &errOut); code != 0 || errOut.Len() != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	text := out.String()
	for _, want := range []string{`"event":"probe_start"`, `"event":"component_stop"`} {
		if !strings.Contains(text, want) {
			t.Errorf("no %s in %s", want, text)
		}
	}
	if !strings.Contains(text, `"event":"probe_socket_open"`) && !strings.Contains(text, `"event":"probe_unavailable"`) {
		t.Errorf("the probe's socket is neither open nor reported: %s", text)
	}
	var b bytes.Buffer
	if code := runWith([]string{"--run-root", root, "--uid", "1", "--probe", "--status"}, &b, &b); code != exitUsage {
		t.Errorf("--probe with --status: exit %d", code)
	}
}

// SPD-1 round 2 (F8): --status --speed runs the daemon with the speed foundation on a folder of
// the test (settings, a stick that rotates its ring, usage), and the results client gets every
// seeded row back.
func TestStatusRunWithSpeed(t *testing.T) {
	root := runRoot(t)
	dir := t.TempDir()
	for _, p := range []string{"conf", "mnt", "mnt/nmb-data", "mnt/nmb-data/nmb"} {
		if err := os.Mkdir(filepath.Join(dir, p), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "conf", "nmb.conf"), []byte("[data_cap]\nperiod = day\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	args := []string{"--run-root", root, "--uid", strconv.Itoa(os.Getuid()), "--status", "--speed", dir}
	if code := runWith(args, &out, &errOut); code != 0 {
		t.Fatalf("exit %d, stderr %q, stdout %q", code, errOut.String(), out.String())
	}
	if want := "daemonprobe: results exit 0 rows " + strconv.Itoa(seedRows) + "\n"; !strings.Contains(out.String(), want) {
		t.Fatalf("no %q in %s", want, out.String())
	}
	slots, _ := filepath.Glob(filepath.Join(dir, "mnt", "nmb-data", "nmb", "results.*.jsonl"))
	if len(slots) < 2 {
		t.Fatalf("the stick's ring did not rotate: %v", slots)
	}
}

// M04A-R15: with a server in the settings, --status --speed also runs a person's speed test
// through the daemon (the runner, the engine, the direct dialer) and gets its one row.
func TestStatusRunWithSpeedTest(t *testing.T) {
	srv, err := fakeserver.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	root := runRoot(t)
	dir := t.TempDir()
	for _, p := range []string{"conf", "mnt", "mnt/nmb-data", "mnt/nmb-data/nmb"} {
		if err := os.Mkdir(filepath.Join(dir, p), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	conf := "[iperf]\ntarget_host = 127.0.0.1\ntarget_port = " + strconv.Itoa(int(srv.Port())) + "\nduration = 3\nparallel = 2\nauto_direction = download\n"
	if err := os.WriteFile(filepath.Join(dir, "conf", "nmb.conf"), []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	args := []string{"--run-root", root, "--uid", strconv.Itoa(os.Getuid()), "--status", "--speed", dir}
	if code := runWith(args, &out, &errOut); code != 0 {
		t.Fatalf("exit %d, stderr %q, stdout %q", code, errOut.String(), out.String())
	}
	if !strings.Contains(out.String(), "daemonprobe: speedtest exit 0 rows 1\n") || !strings.Contains(out.String(), `"status":"ok"`) {
		t.Fatalf("no speed test in %s", out.String())
	}
}
