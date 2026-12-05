package remote

import (
	"errors"
	"strings"
	"sync"
	"testing"

	obslog "nmb/internal/obs/log"
	"nmb/internal/testbed/host"
)

// needleScrubber masks the seeded secrets (the fake of T-C03-15 until C-04 exists).
type needleScrubber struct {
	mu      sync.Mutex
	needles []string
}

func (n *needleScrubber) Scrub(dst, src []byte) []byte {
	n.mu.Lock()
	defer n.mu.Unlock()
	s := string(src)
	for _, x := range n.needles {
		s = strings.ReplaceAll(s, x, "[REDACTED_SECRET]")
	}
	return append(dst, s...)
}

func (n *needleScrubber) RefusedName(name string) bool { return name == "password" }

// T-C03-15 (remote lines; KF-0275, REQ-RM-0130) and T-C03-19 with the log core: the remote sink
// gets the lines as written, already scrubbed, at remote_level and above; a target that is down
// makes the core report sink_failed and never blocks a caller.
func TestCoreToRemote(t *testing.T) {
	ctx := testCtx(t)
	ss := host.Secrets(t)
	secret := ss.New()
	r := newTCPReceiver(t, nil)
	clk := newClock()
	sc := &needleScrubber{needles: []string{secret}}
	core, err := obslog.NewCore(obslog.Options{Clock: clk, PID: 31, Scrubber: sc, Synced: func() bool { return true },
		Settings: obslog.DefaultSettings()})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	s := New(Options{Clock: clk, Target: Target{Kind: KindTCP, Host: "192.0.2.40", Port: 514, IP: true},
		Level: obslog.LevelWarn, Hostname: "box", PID: 31, Dialer: mapDialer{r.addr()}, PlainConfirmed: confirmAll,
		Failed: core.RemoteFailed})
	defer s.Close()
	core.SetRemote(s)
	l, err := core.Register(obslog.CompNetd(), obslog.ComponentOptions{})
	if err != nil {
		t.Fatal(err)
	}
	l.Info("below", "below remote_level")
	l.Error("seeded", "token "+secret, errors.New(secret), obslog.Str("v", secret), obslog.Str("password", secret))
	waitFor(t, ctx, "the error line", func() bool { return len(r.all()) == 1 })
	got := string(r.all()[0])
	ss.Check("remote", []byte(got))
	if !strings.Contains(got, " netd 31 seeded - ") || !strings.Contains(got, `"refused_field":"password"`) {
		t.Errorf("remote message: %s", got)
	}
	down := New(Options{Clock: clk, Target: Target{Kind: KindTLS, Host: reservedHost(), Port: PortTLS},
		Level: obslog.LevelInfo, Dialer: failDialer{}, Failed: core.RemoteFailed})
	defer down.Close()
	core.SetRemote(down)
	for i := range 3000 {
		l.Warn("flood", "the target is down", obslog.Int("i", int64(i)))
	}
	if ctx.Err() != nil {
		t.Fatal("a caller waited for the remote sink")
	}
}
