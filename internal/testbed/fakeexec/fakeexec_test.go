package fakeexec

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"nmb/internal/testbed/clock"
	"nmb/internal/testbed/fakesys"
	"nmb/internal/testbed/host"
	"nmb/platform"
)

// RunOpts is the contract's type under a short name for these tests.
type RunOpts = platform.RunOpts

func TestMain(m *testing.M) { host.Main(m) }

func profile(t *testing.T, name string) fakesys.Profile {
	t.Helper()
	p, err := fakesys.ByName(name)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func recorded(t *testing.T, dir string) []Response {
	t.Helper()
	rs, err := LoadDir(os.DirFS("testdata"), dir)
	if err != nil || len(rs) == 0 {
		t.Fatalf("loading %s: %v (%d answers)", dir, err, len(rs))
	}
	return rs
}

func code(err error) string {
	var e *platform.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// REQ-CT-0013, catalogue row 6: a recorded answer comes back as the real tool gave it, with the
// path the profile records.
func TestRecordedAnswer(t *testing.T) {
	r := New(t, profile(t, "openwrt-25.12-x86-64"), recorded(t, "openwrt"))
	res, err := r.Run(context.Background(), "nft", []string{"--version"}, RunOpts{})
	if err != nil || res.ExitCode != 0 || string(res.Stdout) != "nftables v1.1.6 (Commodore Bullmoose #7)\n" {
		t.Fatalf("res %+v err %v", res, err)
	}
	if calls := r.Calls(); len(calls) != 1 || calls[0].Path != "/usr/sbin/nft" {
		t.Fatalf("calls %+v", calls)
	}
}

// An unknown (tool, args) pair fails the test; there is no default success.
func TestUnknownArgvFails(t *testing.T) {
	rec := host.NewRecorder(t)
	var err error
	rec.Run(func(tb testing.TB) {
		r := New(tb, profile(t, "openwrt-25.12-x86-64"), recorded(t, "openwrt"))
		_, err = r.Run(context.Background(), "nft", []string{"list", "ruleset"}, RunOpts{})
	})
	if !rec.Failed() || code(err) != CodeInternal {
		t.Fatalf("failed %v err %v", rec.Failed(), err)
	}
}

// REQ-WP-0154, REQ-CT-0003: a tool the profile lacks is unsupported with the tool named.
func TestMissingTool(t *testing.T) {
	r := New(t, profile(t, "edge-tool-missing"), recorded(t, "debian"))
	_, err := r.Run(context.Background(), "nft", []string{"--version"}, RunOpts{})
	var e *platform.Error
	if !errors.As(err, &e) || e.Code != CodeUnsupported || e.Needs != "nft" {
		t.Fatalf("err %v", err)
	}
}

// Roadmap 686, KF-0088, F-04d T-CAP-3 and 4.0.6: the real runner looks only at the candidate
// paths, so a tool only in PATH outside the listed folders is not found: unsupported with the
// tool id in needs, the same answer as a tool that is not there at all (review round 3,
// blocking 3: the fake answered permission). The answer names no folder the real runner never
// looked in.
func TestToolOutsidePath(t *testing.T) {
	_, missing := New(t, profile(t, "edge-tool-missing"), recorded(t, "debian")).Run(context.Background(), "nft", []string{"--version"}, RunOpts{})
	r := New(t, profile(t, "edge-tool-outside-folders"), recorded(t, "debian"))
	_, err := r.Run(context.Background(), "nft", []string{"--version"}, RunOpts{})
	var e *platform.Error
	if !errors.As(err, &e) || e.Code != CodeUnsupported || e.Needs != "nft" || err.Error() != missing.Error() {
		t.Fatalf("err %v, want the answer of a missing tool: %v", err, missing)
	}
	_, err = r.Start(context.Background(), "nft", []string{"monitor"}, platform.StartOpts{})
	if code(err) != CodeUnsupported {
		t.Fatalf("start: err %v", err)
	}
}

// F-04d 4.0.6 and 6.2 (detect): a tool found in a candidate folder that fails the owner and mode
// check (here a group-writable folder) is refused with permission, for Run and Start alike.
func TestToolFailingOwnerModeCheck(t *testing.T) {
	r := New(t, profile(t, "edge-tool-group-writable"), recorded(t, "debian"))
	_, err := r.Run(context.Background(), "nft", []string{"--version"}, RunOpts{})
	var e *platform.Error
	if !errors.As(err, &e) || e.Code != CodePermission || e.Needs != "" || !strings.Contains(err.Error(), "group writable") {
		t.Fatalf("run: err %v", err)
	}
	if _, err := r.Start(context.Background(), "nft", []string{"monitor"}, platform.StartOpts{}); code(err) != CodePermission {
		t.Fatalf("start: err %v", err)
	}
}

// F-04d 4.0.6 lists /usr/libexec/... among the candidate paths: a tool in a package's own folder
// below /usr/libexec is found; one beside the candidate folders, or a path that is not clean and
// absolute, is not.
func TestToolCandidateFolders(t *testing.T) {
	deb := profile(t, "debian-13")
	for _, tc := range []struct {
		path  string
		found bool
	}{
		{"/usr/libexec/nftables/nft", true}, {"/usr/libexec/nft", true}, {"/usr/sbin/nft", true}, {"/bin/nft", true},
		{"/usr/local/sbin/nft", false}, {"/usr/libexecx/nft", false}, {"/usr/libexec/../local/sbin/nft", false},
		{"usr/sbin/nft", false}, {"/opt/nft", false},
	} {
		p := deb.With("candidate-"+tc.path, fakesys.Tool{ID: "nft", Present: true, Path: tc.path, Version: "1.1.3"})
		r := New(t, p, recorded(t, "debian"))
		_, err := r.Run(context.Background(), "nft", []string{"--version"}, RunOpts{})
		if found := err == nil; found != tc.found {
			t.Errorf("%s: found %v (err %v), want %v", tc.path, found, err, tc.found)
		}
		if !tc.found && code(err) != CodeUnsupported {
			t.Errorf("%s: code %q, want unsupported", tc.path, code(err))
		}
	}
}

// fakeDeadline is a context whose deadline passes when the fake clock advances by d.
func fakeDeadline(t *testing.T, d time.Duration) (context.Context, *clock.FakeClock) {
	c := clock.New(time.Date(2026, time.November, 12, 8, 0, 0, 0, time.UTC), nil)
	ctx, cancel := c.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx, c
}

// A tool that runs past the deadline is the error timeout (the process group is killed).
func TestTimeout(t *testing.T) {
	hang := Response{Source: "made up: a tool that never ends", Tool: "nft", Args: []string{"monitor"}, Behaviour: BehaviourHang}
	r := New(t, profile(t, "debian-13"), []Response{hang})
	ctx, c := fakeDeadline(t, 5*time.Second)
	errc := make(chan error, 1)
	go func() {
		_, err := r.Run(ctx, "nft", []string{"monitor"}, RunOpts{})
		errc <- err
	}()
	c.Advance(5 * time.Second)
	if err := <-errc; code(err) != CodeTimeout {
		t.Fatalf("err %v", err)
	}
}

// A cancelled hanging tool is context.Canceled, not the platform error timeout.
func TestHangCancelledIsNotTimeout(t *testing.T) {
	hang := Response{Source: "made up", Tool: "nft", Args: []string{"monitor"}, Behaviour: BehaviourHang}
	r := New(t, profile(t, "debian-13"), []Response{hang})
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		_, err := r.Run(ctx, "nft", []string{"monitor"}, RunOpts{})
		errc <- err
	}()
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) || code(err) != "" {
		t.Fatalf("err %v (code %q), want context.Canceled", err, code(err))
	}
}

// A context that is already done gets no recorded answer: a passed deadline is timeout, a
// cancellation is context.Canceled.
func TestDoneContextGetsNoAnswer(t *testing.T) {
	r := New(t, profile(t, "openwrt-25.12-x86-64"), recorded(t, "openwrt"))
	ctx, c := fakeDeadline(t, time.Second)
	c.Advance(time.Second)
	res, err := r.Run(ctx, "nft", []string{"--version"}, RunOpts{})
	if code(err) != CodeTimeout || len(res.Stdout) != 0 {
		t.Fatalf("expired: res %+v err %v", res, err)
	}
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err = r.Run(cctx, "nft", []string{"--version"}, RunOpts{})
	if !errors.Is(err, context.Canceled) || len(res.Stdout) != 0 {
		t.Fatalf("cancelled: res %+v err %v", res, err)
	}
}

// No arguments and one empty argument are two calls with two keys; neither answers the other.
func TestArgumentListsDoNotCollide(t *testing.T) {
	answers := []Response{
		{Source: "made up", Tool: "nft", Args: []string{""}, Stdout: "one empty argument"},
		{Source: "made up", Tool: "nft", Args: []string{"a", "b"}, Stdout: "two"},
	}
	for _, args := range [][]string{nil, {}, {"a", "", "b"}} {
		rec := host.NewRecorder(t)
		var res platform.RunResult
		var err error
		rec.Run(func(tb testing.TB) {
			res, err = New(tb, profile(t, "debian-13"), answers).Run(context.Background(), "nft", args, RunOpts{})
		})
		if !rec.Failed() || code(err) != CodeInternal || len(res.Stdout) > 0 {
			t.Errorf("args %q: answered %q (err %v): an answer recorded for other arguments", args, res.Stdout, err)
		}
	}
	r := New(t, profile(t, "debian-13"), answers)
	if res, err := r.Run(context.Background(), "nft", []string{""}, RunOpts{}); err != nil || string(res.Stdout) != "one empty argument" {
		t.Fatalf("res %+v err %v", res, err)
	}
	if _, err := r.Run(context.Background(), "nft", []string{"a\x00b"}, RunOpts{}); code(err) != CodeInvalid {
		t.Fatalf("an argument with NUL: %v", err)
	}
}

// Two answers for one call fail the test instead of one silently replacing the other.
func TestDuplicateAnswerFails(t *testing.T) {
	a := Response{Source: "made up", Tool: "nft", Args: []string{"--version"}}
	rec := host.NewRecorder(t)
	rec.Run(func(tb testing.TB) { New(tb, profile(t, "debian-13"), []Response{a, a}) })
	if !rec.Failed() {
		t.Fatal("two answers for one call were accepted")
	}
}

// F-04d 4.0.6: a run ended by a signal has no exit status (-1); like any failed run it is
// tool_failed only when the caller asks for it, otherwise the caller reads ExitCode.
func TestKilledAndNotExecutable(t *testing.T) {
	answers := []Response{
		{Source: "made up", Tool: "iw", Args: []string{"dev"}, Behaviour: BehaviourKilled},
		{Source: "made up", Tool: "ip", Args: []string{"link"}, Behaviour: BehaviourNotExecutable},
	}
	r := New(t, profile(t, "debian-13"), answers)
	res, err := r.Run(context.Background(), "iw", []string{"dev"}, RunOpts{})
	if err != nil || res.ExitCode != -1 {
		t.Errorf("killed without FailOnExit: %+v %v; want ExitCode -1 and no error", res, err)
	}
	res, err = r.Run(context.Background(), "iw", []string{"dev"}, RunOpts{FailOnExit: true})
	if code(err) != CodeToolFailed || res.ExitCode != -1 || !strings.Contains(err.Error(), "signal") {
		t.Errorf("killed with FailOnExit: %+v %v", res, err)
	}
	if _, err := r.Run(context.Background(), "ip", []string{"link"}, RunOpts{}); code(err) != CodePermission {
		t.Errorf("not executable: %v", err)
	}
}

func TestOutputOverLimitTruncated(t *testing.T) {
	big := Response{Source: "made up", Tool: "ip", Args: []string{"addr"}, Stdout: strings.Repeat("x", 100)}
	r := New(t, profile(t, "debian-13"), []Response{big})
	res, err := r.Run(context.Background(), "ip", []string{"addr"}, RunOpts{MaxOutput: 10})
	if err != nil || !res.Truncated || len(res.Stdout) != 10 {
		t.Fatalf("res %+v err %v", res, err)
	}
	if _, err := r.Run(context.Background(), "ip", []string{"addr"}, RunOpts{MaxOutput: MaxOutputLimit + 1}); code(err) != CodeInvalid {
		t.Fatalf("an output limit over 1 MiB: %v", err)
	}
}

// F-04d 4.0.6: stdin holds at most 1 MiB; one byte more is refused before anything runs.
func TestStdinLimit(t *testing.T) {
	a := Response{Source: "made up", Tool: "nft", Args: []string{"-f", "-"}}
	r := New(t, profile(t, "debian-13"), []Response{a})
	if _, err := r.Run(context.Background(), "nft", []string{"-f", "-"}, RunOpts{Stdin: make([]byte, MaxStdin+1)}); code(err) != CodeInvalid {
		t.Fatalf("stdin of MaxStdin+1 bytes: %v, want invalid", err)
	}
	if len(r.Calls()) != 0 {
		t.Fatalf("a refused call was recorded as run: %+v", r.Calls())
	}
	if _, err := r.Run(context.Background(), "nft", []string{"-f", "-"}, RunOpts{Stdin: make([]byte, MaxStdin)}); err != nil {
		t.Fatalf("stdin of exactly MaxStdin bytes: %v", err)
	}
}

// REQ-CT-0013: an answer keeps output that is not UTF-8 byte for byte (base64 form), and a
// duration the record did not measure is absent in the file, not 0.
func TestResponseKeepsBytesAndUnmeasuredDuration(t *testing.T) {
	raw := `{"source":"made up","tool":"ip","args":["link"],"exit":0,"stdout":"","stderr":"","stdout_base64":"/wBh"}`
	a, err := Parse(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if a.DurationMs != nil {
		t.Fatalf("an unmeasured duration was read as %d", *a.DurationMs)
	}
	r := New(t, profile(t, "debian-13"), []Response{a})
	res, err := r.Run(context.Background(), "ip", []string{"link"}, RunOpts{})
	if err != nil || !bytes.Equal(res.Stdout, []byte{0xff, 0x00, 'a'}) {
		t.Fatalf("stdout %q %v", res.Stdout, err)
	}
	for _, bad := range []string{
		`{"source":"s","tool":"ip","args":[],"exit":0,"stdout":"x","stderr":"","stdout_base64":"eA=="}`,
		`{"source":"s","tool":"ip","args":[],"exit":0,"stdout":"","stderr":"","stderr_base64":"%%"}`,
		`{"source":"s","tool":"ip","args":[],"exit":0,"duration_ms":-1,"stdout":"","stderr":""}`,
	} {
		if _, err := Parse(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	for _, dir := range []string{"openwrt", "openwrt-armv8", "debian"} {
		for _, rec := range recorded(t, dir) {
			if rec.DurationMs != nil {
				t.Errorf("%s %v: a duration the record did not measure", dir, rec.Args)
			}
		}
	}
}

// O-F04-456: without a masker a failed tool's stderr never reaches the error; with one, only
// the masked text does.
func TestToolFailedKeepsNoUnmaskedStderr(t *testing.T) {
	s := host.Secrets(t)
	tok := s.New()
	fail := Response{Source: "made up", Tool: "pppd", Args: []string{"call", "isp"}, Exit: 2, Stderr: "auth with " + tok + " refused"}
	r := New(t, profile(t, "debian-13"), []Response{fail})
	_, err := r.Run(context.Background(), "pppd", []string{"call", "isp"}, RunOpts{FailOnExit: true})
	if code(err) != CodeToolFailed {
		t.Fatalf("err %v", err)
	}
	s.CheckError("tool_failed error without a masker", err)
	masked := New(t, profile(t, "debian-13"), []Response{fail},
		WithMasker(func(b []byte) []byte { return bytes.ReplaceAll(b, []byte(tok), []byte("[secret]")) }))
	_, err = masked.Run(context.Background(), "pppd", []string{"call", "isp"}, RunOpts{FailOnExit: true})
	s.CheckError("tool_failed error with a masker", err)
	if !strings.Contains(err.Error(), "[secret]") {
		t.Fatalf("masked stderr missing: %v", err)
	}
}

// O-F04-384: the tool's environment is LANG=C plus the names tools.json allows; LANG cannot be
// changed, other names are refused; stdin is closed when no Stdin is given.
func TestEnvNamesChecked(t *testing.T) {
	ok := Response{Source: "made up", Tool: "dnsmasq", Args: []string{"--test"}}
	r := New(t, profile(t, "debian-13"), []Response{ok}, WithAllowedEnv("dnsmasq", "TZ", "LANG"))
	if _, err := r.Run(context.Background(), "dnsmasq", []string{"--test"}, RunOpts{Env: []string{"TZ=UTC"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(context.Background(), "dnsmasq", []string{"--test"}, RunOpts{Stdin: []byte{}}); err != nil {
		t.Fatal(err)
	}
	calls := r.Calls()
	if got := strings.Join(calls[0].Env, " "); got != "LANG=C TZ=UTC" || !calls[0].StdinClosed {
		t.Fatalf("first call: env %q, stdin closed %v", got, calls[0].StdinClosed)
	}
	if got := strings.Join(calls[1].Env, " "); got != "LANG=C" || calls[1].StdinClosed {
		t.Fatalf("second call: env %q, stdin closed %v", got, calls[1].StdinClosed)
	}
	for _, env := range [][]string{{"LD_PRELOAD=x"}, {"LANG=en_US.UTF-8"}, {"TZ"}, {"=x"}} {
		if _, err := r.Run(context.Background(), "dnsmasq", []string{"--test"}, RunOpts{Env: env}); code(err) != CodeInvalid {
			t.Errorf("environment %q: %v", env, err)
		}
	}
}

// REQ-CT-0013: every answer names where it was captured; a file without a source, with an
// unknown field, a bad tool id or two objects is refused.
func TestResponseHasSource(t *testing.T) {
	for _, dir := range []string{"openwrt", "openwrt-armv8", "debian"} {
		for _, a := range recorded(t, dir) {
			if !strings.Contains(a.Source, "section") {
				t.Errorf("%s: source %q names no record section", a.Tool, a.Source)
			}
		}
	}
	bad := []string{
		`{"tool":"nft","args":[],"exit":0,"duration_ms":0,"stdout":"","stderr":""}`,
		`{"source":"s","tool":"nft","args":[],"exit":0,"duration_ms":0,"stdout":"","stderr":"","extra":1}`,
		`{"source":"s","tool":"/usr/sbin/nft","args":[],"exit":0,"duration_ms":0,"stdout":"","stderr":""}`,
		`{"source":"s","tool":"nft","args":[],"exit":300,"duration_ms":0,"stdout":"","stderr":""}`,
		`{"source":"s","tool":"nft","args":[],"exit":0,"duration_ms":0,"stdout":"","stderr":""} {}`,
		`{"source":"s","tool":"nft","args":[],"exit":0,"duration_ms":0,"stdout":"","stderr":"","behaviour":"sometimes"}`,
	}
	for _, b := range bad {
		if _, err := Parse(strings.NewReader(b)); err == nil {
			t.Errorf("accepted %s", b)
		}
	}
}

// FuzzResponseFile: the response parser never panics and accepts only valid answers.
func FuzzResponseFile(f *testing.F) {
	td := os.DirFS("testdata")
	names, _ := fs.Glob(td, "*/*.json")
	for _, n := range names {
		if b, err := fs.ReadFile(td, n); err == nil {
			f.Add(b)
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		r, err := Parse(bytes.NewReader(data))
		if err == nil && r.validate() != nil {
			t.Fatalf("accepted an invalid answer %+v", r)
		}
	})
}
