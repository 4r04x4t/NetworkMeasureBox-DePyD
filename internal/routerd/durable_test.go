package routerd

import (
	"net/netip"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"nmb/internal/probe/outage"
	"nmb/internal/statefile"
	tclock "nmb/internal/testbed/clock"
	fakeicmp "nmb/internal/testbed/fakes/icmp"
)

// newDurableBed is the probe bed of TestDaemonMeasures (every request answered after 20 ms,
// the clock moved in steps of 10 ms with the engine's rounds waited for) with the outage
// engine's place on the same folder as the minute files; place says whether that folder is there.
func newDurableBed(t *testing.T, place bool, d Durable) *probeBed {
	t.Helper()
	b := newProbeBed(t, func(int, netip.Addr) fakeicmp.Behaviour { return fakeicmp.Behaviour{Delay: 20 * time.Millisecond} })
	b.durable = d
	if place {
		if err := os.Mkdir(b.data, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	b.cfg.Outage = OutageConfig{StickRule: statefile.FileRule{UID: b.uid, GID: statefile.AnyGroup, Mode: 0o600},
		Stick: func() (*statefile.Dir, error) {
			return statefile.OpenRoot("DATA", b.data, statefile.DirRule{UID: b.uid, GID: statefile.AnyGroup, Mode: 0o700})
		}}
	return b
}

// recordWith moves the clock on tick by tick until the record has the wanted state and error
// codes and a probe_store member, and gives its details. (The record is renewed at the loop's
// ticks, some time after the minute was written.)
func (b *probeBed) recordWith(state string, want ...string) map[string]any {
	b.t.Helper()
	const maxTicks = 12
	sort.Strings(want)
	for tick := 0; ; tick++ {
		a := b.record()
		errs, _ := a.Record["errors"].([]any)
		codes := eventsOf(errs)
		sort.Strings(codes)
		if a.Known && a.Record["state"] == state && reflect.DeepEqual(codes, want) && a.details()["probe_store"] != nil {
			return a.details()
		}
		if tick == maxTicks {
			b.t.Fatalf("the record never was %s with the errors %v: state %v, errors %v, details %v", state, want, a.Record["state"], codes, a.details())
		}
		b.advance(TickPeriod, 10*time.Millisecond)
	}
}

// P-10a, verifier finding F10: a profile whose durable place is a folder of the machine's disk
// and must be there (the full profile's state folder). With the folder in place the record is
// ok and names the place with the profile's code, never "usb": in probe_store, outage_store and
// in the probe_store line.
func TestRequiredDurablePlaceInUse(t *testing.T) {
	b := newDurableBed(t, true, Durable{Code: "disk", Required: true})
	done := b.startProbe()
	b.advance(70*time.Second, 10*time.Millisecond) // the minute 10:00 is written some seconds after its end
	d := b.recordWith("ok")
	wantValues(t, "details", d, map[string]any{"probe_store": "disk", "outage_store": "disk", "line": outage.LineUp})
	if code := b.stopProbe(done); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	if out := b.out.String(); !strings.Contains(out, `"event":"probe_store","msg":"probe minutes stored","values":{"store":"disk"}`) ||
		strings.Contains(out, `"usb"`) {
		t.Fatalf("the daemon's lines: %s", out)
	}
}

// F10: the same profile without its folder (missing here; a folder of another owner or mode is
// refused the same way): the daemon goes on measuring into RAM and memory, and it says so: the
// record is degraded and its errors name the two stores that are not where they belong. It must
// not say ok with no error.
func TestRequiredDurablePlaceMissing(t *testing.T) {
	b := newDurableBed(t, false, Durable{Code: "disk", Required: true})
	done := b.startProbe()
	b.advance(70*time.Second, 10*time.Millisecond) // the minute 10:00 is written some seconds after its end
	d := b.recordWith("degraded", errOutageStore, errProbeStore)
	wantValues(t, "details", d, map[string]any{"probe_store": "ram", "outage_store": "memory", "probe": stateProbeOK})
	if code := b.stopProbe(done); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// F10, the router's side: without Required (the zero value, the router profile) a missing stick
// is a normal state: the record stays ok with no error and says "ram" and "memory"; and with the
// stick the codes are "usb", as before the durable place had a type.
func TestRouterDurablePlaceIsUnchanged(t *testing.T) {
	for _, stick := range []bool{false, true} {
		b := newDurableBed(t, stick, Durable{})
		done := b.startProbe()
		b.advance(70*time.Second, 10*time.Millisecond) // the minute 10:00 is written some seconds after its end
		d := b.recordWith("ok")
		want := map[string]any{"probe_store": "ram", "outage_store": "memory"}
		if stick {
			want = map[string]any{"probe_store": "usb", "outage_store": "usb"}
		}
		wantValues(t, "details", d, want)
		if code := b.stopProbe(done); code != ExitOK {
			t.Fatalf("stick %v: exit %d", stick, code)
		}
	}
}

// F10: the code of a place: only the durable place's code is the profile's; "ram", "memory" and
// "failed" stay as they are, and the zero value changes nothing.
func TestPlaceCode(t *testing.T) {
	for _, c := range []struct {
		d        Durable
		in, want string
	}{
		{Durable{}, "usb", "usb"}, {Durable{}, "ram", "ram"}, {Durable{Code: "disk"}, "usb", "disk"},
		{Durable{Code: "disk"}, "ram", "ram"}, {Durable{Code: "disk"}, "memory", "memory"}, {Durable{Code: "disk"}, "failed", "failed"},
	} {
		if got := c.d.placeCode(c.in); got != c.want {
			t.Errorf("%+v.placeCode(%q) = %q, want %q", c.d, c.in, got, c.want)
		}
	}
}

// F10, each store by itself: the outage engine's place counts only once it was looked for
// ("memory" before the first look says nothing), its error is its own code, the time since
// which it holds stays while it holds, and it goes when the place is back.
func TestDurableErrorsOfOneStore(t *testing.T) {
	stick := func() (*statefile.Dir, error) { return nil, os.ErrNotExist }
	ow := &outageWatch{cfg: OutageConfig{Stick: stick}, store: outageMemory}
	clk := tclock.New(testStart(), nil)
	dm := &daemon{clock: clk, durable: Durable{Code: "disk", Required: true}, outage: ow}
	if errs := dm.durableErrors(); len(errs) != 0 {
		t.Fatalf("before the place was looked for: %v", errs)
	}
	ow.looked = true
	first := dm.durableErrors()
	if len(first) != 1 || first[0].Code != errOutageStore || first[0].SinceTS != testStart().UnixMilli() {
		t.Fatalf("the outage store alone: %+v", first)
	}
	clk.Advance(time.Minute)
	if again := dm.durableErrors(); len(again) != 1 || again[0] != first[0] {
		t.Fatalf("a minute later: %+v, want %+v", again, first)
	}
	ow.store = "disk"
	if errs := dm.durableErrors(); len(errs) != 0 {
		t.Fatalf("with the place back: %v", errs)
	}
	ow.store = outageMemory
	if errs := dm.durableErrors(); len(errs) != 1 || errs[0].SinceTS != testStart().Add(time.Minute).UnixMilli() {
		t.Fatalf("gone again: %+v", errs)
	}
	dm.durable.Required = false
	if errs := dm.durableErrors(); errs != nil {
		t.Fatalf("not required: %v", errs)
	}
	// the speed store that could not be opened, alone
	dm = &daemon{clock: clk, durable: Durable{Required: true}, speedDeps: SpeedDeps{Enabled: true, Stick: stick}}
	dm.speed.failed = true
	if errs := dm.durableErrors(); len(errs) != 1 || errs[0].Code != errResultsStore {
		t.Fatalf("the speed store alone: %+v", errs)
	}
	dm.speedDeps.Enabled = false
	if errs := dm.durableErrors(); len(errs) != 0 {
		t.Fatalf("a speed store that is off: %+v", errs)
	}
}
