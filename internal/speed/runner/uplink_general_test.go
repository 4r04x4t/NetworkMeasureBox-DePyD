//go:build !router

package runner

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"nmb/internal/speed"
	"nmb/internal/speedstore"
	tclock "nmb/internal/testbed/clock"
)

// uplinkFixture is a runner with a measuring uplink and a pinned dialer that records its link.
type uplinkFixture struct {
	*fixture
	mu     sync.Mutex
	pinned []string
	up     Uplink
	upErr  error
}

func newUplinkFixture(t *testing.T) *uplinkFixture {
	t.Helper()
	clk := tclock.New(testStart(), time.UTC)
	st, err := speedstore.Open(speedstore.Options{Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	u := &uplinkFixture{up: Uplink{Link: "wlan0", Src4: netip.MustParseAddr("192.0.2.7")}}
	f := &fixture{t: t, clk: clk, eng: &fakeEngine{}, links: &fakeLinks{step: 100}, store: &testStore{Store: st}, conf: defaults(t),
		line: "up", sync: true}
	unbound := func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("unbound dial") }
	r, err := New(Options{Clock: clk, Engine: f.eng, EngineVersion: "m09a.1", Store: f.store, Settings: f.settings,
		Links: f.links, Dial: unbound, Line: f.lineState, Synced: f.synced, FirstDelay: time.Minute,
		GeneralOptions: GeneralOptions{Uplink: u.choose, PinDial: u.pin}})
	if err != nil {
		t.Fatal(err)
	}
	f.r = r
	t.Cleanup(r.Close)
	u.fixture = f
	return u
}

func (u *uplinkFixture) choose() (Uplink, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.up, u.upErr
}

func (u *uplinkFixture) pin(link string) speed.DialFunc {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.pinned = append(u.pinned, link)
	return func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("pinned dial") }
}

// G5c: the run takes the chosen uplink (not the default route's wan0), its engine gets the
// dialer pinned to it, and the row names the link and its source address.
func TestRunBoundToUplink(t *testing.T) {
	u := newUplinkFixture(t)
	u.person()
	calls := u.eng.calls()
	if len(calls) != 1 || calls[0].Link.Name != "wlan0" {
		t.Fatalf("engine calls %+v", calls)
	}
	if _, err := calls[0].Dial(t.Context(), "tcp4", "192.0.2.10:5201"); err == nil || err.Error() != "pinned dial" {
		t.Fatalf("the engine's dial is not the pinned one: %v", err)
	}
	if len(u.pinned) != 1 || u.pinned[0] != "wlan0" {
		t.Fatalf("pinned %v", u.pinned)
	}
	rows := u.rows()
	if len(rows) != 1 || str(rows[0].BoundIface) != "wlan0" || str(rows[0].BoundIP) != "192.0.2.7" {
		t.Fatalf("row %+v", rows)
	}
}

// G5c: a chosen uplink that cannot carry the run (none chosen, or no address of the server's
// family) is no run on another link: the row is skipped with link_missing and nothing is dialled.
func TestRunUplinkMissing(t *testing.T) {
	for name, set := range map[string]func(u *uplinkFixture){
		"no uplink":   func(u *uplinkFixture) { u.upErr = ErrNoUplink },
		"no address4": func(u *uplinkFixture) { u.up.Src4 = netip.Addr{} },
	} {
		t.Run(name, func(t *testing.T) {
			u := newUplinkFixture(t)
			set(u)
			u.person()
			if n := len(u.eng.calls()); n != 0 || len(u.pinned) != 0 {
				t.Fatalf("engine ran %d times, pinned %v", n, u.pinned)
			}
			rows := u.rows()
			if len(rows) != 1 || str(rows[0].ReasonCode) != string(reasonLinkMissing) || rows[0].BoundIface != nil {
				t.Fatalf("row %+v", rows)
			}
		})
	}
}
