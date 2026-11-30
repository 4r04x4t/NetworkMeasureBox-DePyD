package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nmb/internal/statefile"
	"nmb/internal/testbed/tier"
)

// pendBed is a bed with the pending folder and a channel of event kinds.
type pendBed struct {
	*bed
	pendDir string
	kinds   chan string
}

func newPendBed(t *testing.T) *pendBed {
	b := &pendBed{bed: newBed(t), pendDir: filepath.Join(t.TempDir(), "config"), kinds: make(chan string, 64)}
	if err := os.Mkdir(b.pendDir, 0o750); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *pendBed) openWith(startup bool) *Store {
	b.t.Helper()
	opts := b.options()
	opts.PendingDir, opts.PendingRule, opts.Startup = b.pendDir, statefile.DirRule{UID: me(), GID: statefile.AnyGroup}, startup
	opts.Events = func(e Event) {
		select {
		case b.kinds <- e.Kind:
		default:
		}
	}
	s, err := Open(opts)
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(func() { _ = s.Close() })
	return s
}

// waitKind waits for an event of kind (the fake clock runs AfterFunc on its own goroutine).
func (b *pendBed) waitKind(kind string) {
	b.t.Helper()
	hung := tier.RealDeadline(b.t, waitLimit)
	for {
		select {
		case k := <-b.kinds:
			if k == kind {
				return
			}
		case <-hung.Done():
			b.t.Fatalf("no %s event within %v", kind, waitLimit)
		}
	}
}

// waitLimit only fails a hung test: every wait it bounds is on the fake clock's goroutines.
const waitLimit = 20 * time.Second

// waitSignal waits for one value on ch, failing with what after waitLimit.
func waitSignal[T any](t *testing.T, ch <-chan T, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-tier.RealDeadline(t, waitLimit).Done():
		t.Fatalf("no %s within %v", what, waitLimit)
	}
}

func (b *pendBed) record() (map[string]any, bool) {
	data, err := os.ReadFile(filepath.Join(b.pendDir, PendingName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, false
	}
	if err != nil {
		b.t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		b.t.Fatal(err)
	}
	return m, true
}

func timed(t *testing.T, s *Store, key, v string, wait time.Duration) Result {
	t.Helper()
	res, err := s.Writer("api").UpdateTimed(t.Context(), []Change{set(key, v)}, wait)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// TestRevertRestoresVersion: Revert writes a kept version back as a whole, keeping the replaced
// file as a version with reason revert; a name that is not a kept version is refused
// (REQ-TS-0194, REQ-RE-0194; F-04a 3.10.5; brief 7: a version name must be one of Versions()).
func TestRevertRestoresVersion(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n\n[iperf]\nduration = 17\n")
	s := b.open()
	res, err := update(s, "api", set("web.port", "8081"), set("iperf.duration", "20"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Revert(t.Context(), res.Version)
	if err != nil {
		t.Fatal(err)
	}
	if get(t, s, "web.port") != "8080" || get(t, s, "iperf.duration") != "17" || b.read() != "[web]\nport = 8080\n\n[iperf]\nduration = 17\n" {
		t.Fatalf("not reverted: %q", b.read())
	}
	if !slices.Equal(got.Changed, []string{"iperf.duration", "web.port"}) || !strings.HasSuffix(got.Version, ".revert") {
		t.Fatalf("result %+v", got)
	}
	for _, bad := range []string{"", "nmb.conf", "../nmb.conf", "nmb.conf.999999.20261130T100000Z.save", FileName + ".lock"} {
		if _, err := s.Revert(t.Context(), bad); !errors.Is(err, ErrUnknownVersion) {
			t.Errorf("Revert(%q): %v", bad, err)
		}
	}
}

// checkRecord: pending.json holds exactly the B8 members, for res.
func (b *pendBed) checkRecord(res Result) {
	b.t.Helper()
	rec, ok := b.record()
	if !ok || res.ChangeID == "" {
		b.t.Fatal("no pending record")
	}
	var names []string
	for k := range rec {
		names = append(names, k)
	}
	slices.Sort(names)
	want := []string{"boot", "change_id", "deadline_s", "format", "keys", "started_ts", "version"}
	if !slices.Equal(names, want) || rec["change_id"] != res.ChangeID || rec["deadline_s"] != 60.0 ||
		rec["started_ts"] != float64(b.clock.Wall().Unix()) || rec["version"] != res.Version {
		b.t.Fatalf("record %v", rec)
	}
}

// TestConfirmPendingStoresNoMono: pending.json holds exactly format, version, keys, change_id,
// boot, started_ts and deadline_s (nothing from Mono); Confirm keeps the change; without it the
// deadline reverts; a restart with a record reverts at start-up (reason startup), an open that
// is not the start-up step does not (B8, C01-R07, F-04a 3.10.5).
func TestConfirmPendingStoresNoMono(t *testing.T) {
	b := newPendBed(t)
	b.write("[web]\nport = 8080\n")
	s := b.openWith(false)
	res := timed(t, s, "web.port", "8081", time.Minute)
	b.checkRecord(res)
	if err := s.Confirm("other"); !errors.Is(err, ErrUnknownChange) {
		t.Fatalf("Confirm(other): %v", err)
	}
	if err := s.Confirm(res.ChangeID); err != nil {
		t.Fatal(err)
	}
	b.clock.Advance(2 * time.Minute)
	if _, ok := b.record(); ok || get(t, s, "web.port") != "8081" {
		t.Fatal("a confirmed change was reverted or its record kept")
	}
	timed(t, s, "web.port", "8082", time.Minute)
	b.clock.Advance(61 * time.Second)
	b.waitKind("config_reverted")
	if _, ok := b.record(); ok || get(t, s, "web.port") != "8081" {
		t.Fatalf("deadline: port %s", get(t, s, "web.port"))
	}
	timed(t, s, "web.port", "8083", time.Minute)
	_ = s.Close()
	plain := b.openWith(false)
	if get(t, plain, "web.port") != "8083" {
		t.Fatal("an open outside the start-up step reverted")
	}
	_ = plain.Close()
	again := b.openWith(true)
	if _, ok := b.record(); ok || get(t, again, "web.port") != "8081" {
		t.Fatalf("start-up: port %s", get(t, again, "web.port"))
	}
}

// TestTimedRevertOnlyPendingKeys: a timed [web] port change, then an untimed change of another
// key: the deadline writes back the port only, the other value stays; a change of the port
// while pending and a second timed change are refused with confirm_pending (C01-R11, O-F04-175).
func TestTimedRevertOnlyPendingKeys(t *testing.T) {
	b := newPendBed(t)
	b.write("[web]\nport = 8080\n\n[iperf]\nduration = 17\n")
	s := b.openWith(false)
	timed(t, s, "web.port", "8081", time.Minute)
	if _, err := update(s, "api", set("iperf.duration", "20")); err != nil {
		t.Fatal(err)
	}
	if _, err := update(s, "api", set("web.port", "8090")); codeOf(err) != codeConfirmPending {
		t.Fatalf("port changed while pending: %v", err)
	}
	if _, err := s.Writer("api").UpdateTimed(t.Context(), []Change{set("iperf.duration", "21")}, time.Minute); codeOf(err) != codeConfirmPending {
		t.Fatalf("second timed change: %v", err)
	}
	b.clock.Advance(time.Minute)
	b.waitKind("config_reverted")
	if get(t, s, "web.port") != "8080" || get(t, s, "iperf.duration") != "20" {
		t.Fatalf("port %s duration %s", get(t, s, "web.port"), get(t, s, "iperf.duration"))
	}
}

// TestBrokenPendingRemovedAtStart: a pending.json that cannot be read as a record is removed
// at start-up and reported; the file stays as it is (brief 7).
func TestBrokenPendingRemovedAtStart(t *testing.T) {
	b := newPendBed(t)
	b.write("[web]\nport = 8080\n")
	if err := os.WriteFile(filepath.Join(b.pendDir, PendingName), []byte(`{"format":1,"version":"nmb.conf.000001.20261130T100000Z.save","keys":["web.port"],`+
		`"change_id":"ab","boot":"","started_ts":1,"deadline_s":60,"mono":5}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := b.openWith(true)
	b.waitKind("config_revert_failed")
	if _, ok := b.record(); ok || get(t, s, "web.port") != "8080" {
		t.Fatal("broken record kept or file changed")
	}
}
