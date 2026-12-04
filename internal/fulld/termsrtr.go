//go:build !router

package fulld

import (
	"context"
	"runtime/debug"
	"time"

	"nmb/internal/clock"
	"nmb/internal/speed"
	"nmb/internal/speed/rtr"
	"nmb/internal/statefile/kernrand"
	"nmb/internal/web/api/terms"
)

// rtrTermsDeps are the outside parts of the RTR card: the state the engine reads and the dial
// and clock of the one settings call that reads RTR's terms (no client UUID: RTR registers
// nothing).
type rtrTermsDeps struct {
	st     rtrState
	dial   speed.DialFunc
	clk    clock.Clock
	engine func(rtr.Deps) (*rtr.Engine, error)
}

// rtrTerms is the RTR card's parts (package TERMS, slice 2): the consent record of
// nmbd --rtr-accept, written and removed by the same functions (rtr.Accept, rtr.Withdraw).
func (p Places) rtrTerms(st rtrState, clk clock.Clock) terms.RTRDeps {
	return rtrTermsDeps{st: st, dial: SystemRTRConsent(rootUID).Dial, clk: clk,
		engine: func(d rtr.Deps) (*rtr.Engine, error) { return rtr.New(d, rtr.Config{}) }}.deps()
}

func (d rtrTermsDeps) deps() terms.RTRDeps {
	return terms.RTRDeps{State: d.state, Terms: d.terms, Accept: d.accept, Withdraw: d.withdraw}
}

func (d rtrTermsDeps) make() (*rtr.Engine, error) {
	return d.engine(rtr.Deps{Random: kernrand.Read, Version: Identity(debug.ReadBuildInfo), State: d.st})
}

func (d rtrTermsDeps) state() terms.RTRState {
	e, err := d.make()
	if err != nil {
		return terms.RTRState{}
	}
	s := terms.RTRState{Service: e.Service().ID}
	if c, ok := rtr.Consent(d.st, e.Service()); ok {
		s.Accepted, s.Version, s.URL, s.AcceptedAt = true, c.TermsVersion, c.TermsURL, c.AcceptedAt
	}
	return s
}

func (d rtrTermsDeps) fetch(ctx context.Context, e *rtr.Engine) (rtr.Terms, error) {
	ctx, cancel := d.clk.WithTimeout(ctx, rtrTermsBound)
	defer cancel()
	return e.Terms(ctx, speed.Request{Dial: d.dial, Clock: d.clk})
}

func (d rtrTermsDeps) terms(ctx context.Context) (terms.RTRTerms, error) {
	e, err := d.make()
	if err != nil {
		return terms.RTRTerms{}, err
	}
	t, err := d.fetch(ctx, e)
	if err != nil {
		return terms.RTRTerms{}, err
	}
	return terms.RTRTerms{Version: t.Version, URL: t.URL}, nil
}

// accept reads RTR's terms again and stores the consent only when they are still the version
// the owner was shown.
func (d rtrTermsDeps) accept(ctx context.Context, shown int64, at time.Time) error {
	e, err := d.make()
	if err != nil {
		return err
	}
	t, err := d.fetch(ctx, e)
	if err != nil {
		return err
	}
	if t.Version != shown {
		return terms.ErrTermsChanged
	}
	return rtr.Accept(d.st, e.ControlURL(), t.Version, t.URL, at)
}

func (d rtrTermsDeps) withdraw() error {
	e, err := d.make()
	if err != nil {
		return err
	}
	return rtr.Withdraw(d.st, e.ControlURL())
}
