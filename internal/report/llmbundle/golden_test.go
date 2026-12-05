//go:build !router

package llmbundle

import (
	"context"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/redact"
	"nmb/internal/redact/redacttest"
	fakeclock "nmb/internal/testbed/clock"
)

// golden compares got with testdata/name. On a difference the new text is kept in the test's
// artifact folder (go test -artifacts), to be reviewed and copied over the golden file.
func golden(t *testing.T, name, got string) {
	t.Helper()
	want, err := os.DirFS("testdata").(fs.ReadFileFS).ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) == got {
		return
	}
	p := filepath.Join(t.ArtifactDir(), name)
	if err := os.WriteFile(p, []byte(got), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Fatalf("%s differs from the golden file; the new text is %s", name, p)
}

func makeBundle(t *testing.T, d Deps, fresh bool) string {
	t.Helper()
	b, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	text, err := b.Make(context.Background(), Options{Fresh: fresh})
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// The whole fresh bundle of a Raspberry Pi behind a router, section for section.
func TestGoldenFresh(t *testing.T) {
	golden(t, "bundle_fresh.md", makeBundle(t, boxDeps(t), true))
}

// A passive bundle runs no probe: every active section says so.
func TestGoldenPassive(t *testing.T) {
	d := boxDeps(t)
	ran := false
	d.Probes = Probes{MTR: func(context.Context, netip.Addr) (MTRResult, error) { ran = true; return MTRResult{}, nil }}
	text := makeBundle(t, d, false)
	if ran || strings.Count(text, notFresh) < 4 {
		t.Fatalf("probes ran (%v) or not said (%d)", ran, strings.Count(text, notFresh))
	}
	golden(t, "bundle_passive.md", text)
}

// Secrets, the chat id, the SSID, the public address and the MAC addresses never leave the box.
func TestNoLeak(t *testing.T) {
	text := makeBundle(t, boxDeps(t), true)
	planted := redact.Needles{{Key: "token", Value: plantA, Kind: redact.KindSecret},
		{Key: "password", Value: plantB, Kind: redact.KindSecret},
		{Key: "ssid", Value: plantSSID, Kind: redact.KindPersonal}}
	if leaks := redacttest.Find([]byte(text), planted, redacttest.MinPart); len(leaks) > 0 {
		t.Fatalf("leaks: %+v", leaks)
	}
	for _, s := range []string{plantChat, publicAddr.String(), "continued-secret-line", "02:00:00:01:02:03", "02:00:00:09:09:09"} {
		if strings.Contains(text, s) {
			t.Fatalf("%q left the box", s)
		}
	}
}

// One part's failure is that section's line; the rest of the bundle is made.
func TestSectionsDegrade(t *testing.T) {
	d := boxDeps(t)
	d.History = nil
	d.Links = func() ([]Link, error) { return nil, errSTUN }
	d.Probes.MTR = func(context.Context, netip.Addr) (MTRResult, error) { panic("probe fault") }
	text := makeBundle(t, d, true)
	for _, want := range []string{"not available: no source on this box", "not available: " + errSTUN.Error(), "## 15. Sanitized Configuration"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q", want)
		}
	}
}

// A section that does not end in its limit is cut off with a line; a panic is a line.
func TestGuarded(t *testing.T) {
	clk := fakeclock.New(t0, time.UTC)
	done := make(chan []string, 1)
	go func() {
		done <- guarded(context.Background(), clk, time.Second, func(ctx context.Context) ([]string, error) {
			<-ctx.Done()
			return []string{"late"}, nil
		})
	}()
	var got []string
	for got == nil {
		clk.Advance(time.Second)
		select {
		case got = <-done:
		default:
		}
	}
	if len(got) != 1 || !strings.Contains(got[0], "time limit") {
		t.Fatalf("%v", got)
	}
	got = guarded(context.Background(), clk, time.Second, func(context.Context) ([]string, error) { panic("x") })
	if got[0] != na(errPanic.Error()) {
		t.Fatalf("%v", got)
	}
}

// One bundle at a time; a second request while one is made is refused.
func TestBusy(t *testing.T) {
	d := boxDeps(t)
	b, _ := New(d)
	b.mu.Lock()
	if _, err := b.Make(context.Background(), Options{}); err != ErrBusy {
		t.Fatalf("%v", err)
	}
	b.mu.Unlock()
	if _, err := New(Deps{}); err == nil {
		t.Fatal("made without a clock")
	}
}

// The probes of a fresh bundle are taken again within a minute, not sent again.
func TestFreshReuse(t *testing.T) {
	d := boxDeps(t)
	n := 0
	d.Probes.STUN = func(context.Context) (STUNResult, error) { n++; return STUNResult{}, errSTUN }
	b, _ := New(d)
	for range 2 {
		if _, err := b.Make(context.Background(), Options{Fresh: true}); err != nil {
			t.Fatal(err)
		}
	}
	if n != 1 {
		t.Fatalf("STUN asked %d times", n)
	}
}

func TestCut(t *testing.T) {
	s := strings.Repeat("line\n", 100)
	got := Cut(s, 60)
	if len(got) > 60 || !strings.HasSuffix(got, cutMark) {
		t.Fatalf("%q", got)
	}
	if Cut("short", 60) != "short" {
		t.Fatal("cut a short text")
	}
}
