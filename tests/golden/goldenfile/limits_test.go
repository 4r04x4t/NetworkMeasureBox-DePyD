package goldenfile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The input validations of brief section 9, each with the values just inside and just outside
// its limit (verifier F-05a round 2, blocking 4: none of them had a test that failed without it).

func callInput(extra string) string {
	return `{"kind": "call", "call": "calc", ` + extra + `}`
}

func checkInputs(t *testing.T, accept, refuse map[string]string) {
	t.Helper()
	for name, in := range accept {
		if _, err := ParseInput([]byte(in)); err != nil {
			t.Errorf("%s: refused: %v", name, err)
		}
	}
	for name, in := range refuse {
		if _, err := ParseInput([]byte(in)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func uname(field string) string {
	return `"host": {"uname": ["Linux", "` + field + `", "6.12.0-test", "#1 SMP", "aarch64"]}`
}

// Host facts: CPU count 1-256, uname fields and the host name printable ASCII of 1 to 64 bytes,
// user and group ids 0-65535.
func TestHostBlockLimits(t *testing.T) {
	checkInputs(t, map[string]string{
		"1 CPU": callInput(`"host": {"cpus": 1}`), "256 CPUs": callInput(`"host": {"cpus": 256}`),
		"uname of 64 bytes": callInput(uname(strings.Repeat("n", 64))), "host name": callInput(`"host": {"hostname": "nmb-test"}`),
		"uid 0": callInput(`"host": {"uid": 0}`), "uid 65535": callInput(`"host": {"uid": 65535}`), "gid 65535": callInput(`"host": {"gid": 65535}`),
	}, map[string]string{
		"0 CPUs": callInput(`"host": {"cpus": 0}`), "257 CPUs": callInput(`"host": {"cpus": 257}`),
		"affinity past the CPUs": callInput(`"host": {"affinity": [256]}`),
		"uname of 65 bytes":      callInput(uname(strings.Repeat("n", 65))),
		"uname not ASCII":        callInput(uname("né")), "uname control byte": callInput(uname(`n\u0001`)),
		"uname empty": callInput(uname("")), "uname of four fields": callInput(`"host": {"uname": ["a", "b", "c", "d"]}`),
		"host name of 65 bytes": callInput(`"host": {"hostname": "` + strings.Repeat("h", 65) + `"}`),
		"uid 65536":             callInput(`"host": {"uid": 65536}`), "gid -1": callInput(`"host": {"gid": -1}`),
		"pid 0": callInput(`"host": {"pid": 0}`), "page size 1000": callInput(`"host": {"page_size": 1000}`),
		"negative load": callInput(`"host": {"loadavg": [0, -1, 0]}`), "sysconf name": callInput(`"host": {"sysconf": {"ARG_MAX": 1}}`),
	})
}

// Recording fakes: a declared write sink lies under /proc/sys/ or /sys/, without "..".
func TestSinkWritesUnderProcSysOrSys(t *testing.T) {
	w := func(p string) string { return callInput(`"sinks": {"writes": ["` + p + `"]}`) }
	checkInputs(t, map[string]string{
		"/proc/sys": w("/proc/sys/net/ipv4/ip_forward"), "/sys": w("/sys/class/net/eth9/queues/rx-0/rps_cpus"),
	}, map[string]string{
		"/etc": w("/etc/sysctl.conf"), "dot-dot": w("/proc/sys/../../etc/shadow"), "/proc/sysrq": w("/proc/sysrq-trigger"),
		"relative": w("proc/sys/net"), "/proc": w("/proc/self/mem"), "/sysx": w("/sysx/a"),
	})
	checkInputs(t, map[string]string{"which": callInput(`"sinks": {"which": {"nft": "/usr/sbin/nft", "iptables": null}}`)},
		map[string]string{
			"which relative path": callInput(`"sinks": {"which": {"nft": "nft"}}`),
			"answer rc 256":       callInput(`"sinks": {"answers": [{"argv": ["nft"], "rc": 256, "stdout": "", "stderr": ""}]}`),
			"answer without argv": callInput(`"sinks": {"answers": [{"argv": [], "rc": 0, "stdout": "", "stderr": ""}]}`),
		})
}

// Patches point a constant at a path inside /tmp/case/ only.
func TestPatchPathInsideCaseFolder(t *testing.T) {
	pt := func(path string) string {
		return callInput(`"patch": [{"module": "nmb.netd.interfaces", "name": "SYS_CLASS_NET", "path": "` + path + `"}]`)
	}
	checkInputs(t, map[string]string{"inside": pt("/tmp/case/sys/class/net")}, map[string]string{
		"the folder itself": pt("/tmp/case"), "a sibling": pt("/tmp/cases/sys"), "dot-dot": pt("/tmp/case/../../etc"),
		"elsewhere": pt("/sys/class/net"), "relative": pt("tmp/case/x"),
		"not a constant": callInput(`"patch": [{"module": "nmb.netd.interfaces", "name": "sys_class_net", "path": "/tmp/case/x"}]`),
	})
}

// An exchange has at most 4,096 frames of at most 64 KiB each.
func TestExchangeLimits(t *testing.T) {
	ex := func(frames int, bytes int) string {
		frame := `{"dir": "to_box", "data": "` + strings.Repeat("00", bytes) + `", "note": ""}`
		return `{"kind": "exchange", "role": "client", "frames": [` + strings.TrimSuffix(strings.Repeat(frame+",", frames), ",") + `]}`
	}
	checkInputs(t, map[string]string{"4096 frames": ex(maxFrames, 1), "a frame of 64 KiB": ex(1, maxFrameBytes)},
		map[string]string{"4097 frames": ex(maxFrames+1, 1), "a frame of 64 KiB + 1": ex(1, maxFrameBytes+1), "no frame": ex(0, 1)})
}

// A declared event is the behaviour under test: event and argument only, no outcome, no value.
func TestDeclaredEventCarriesNoOutcome(t *testing.T) {
	d := func(ev string) string { return callInput(`"declare": [` + ev + `]`) }
	checkInputs(t, map[string]string{"event and argument": d(`{"event": "subprocess.Popen", "arg": "nft -f -"}`)},
		map[string]string{
			"with an outcome": d(`{"event": "subprocess.Popen", "arg": "nft -f -", "outcome": "refused"}`),
			"with a value":    d(`{"event": "open", "arg": "/proc/sys/net/x", "value": "1"}`),
			"unwatched event": d(`{"event": "time.sleep", "arg": "1"}`),
		})
}

// A differential input file of 1 MiB is read; one byte more is refused before it is decoded
// (section 9), with the same reader as a case file.
func TestInputFileSizeLimit(t *testing.T) {
	dir := t.TempDir()
	sized := func(n int) string {
		head, tail := `{"kind": "call", "call": "calc", "args": {"x": "`, `"}}`
		return head + strings.Repeat("a", n-len(head)-len(tail)) + tail
	}
	for name, n := range map[string]int{"a.json": MaxFileBytes, "b.json": MaxFileBytes + 1} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(sized(n)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ReadInput(dir, "a.json"); err != nil {
		t.Errorf("an input of 1 MiB refused: %v", err)
	}
	// Refused by its size before a byte is read: the file is not even readable (the tests never
	// run as root), so a reader without the size check would fail otherwise.
	if err := os.Chmod(filepath.Join(dir, "b.json"), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadInput(dir, "b.json"); !errors.Is(err, ErrUsage) || !strings.Contains(err.Error(), "larger than 1 MiB") {
		t.Errorf("an input above 1 MiB: %v", err)
	}
}
