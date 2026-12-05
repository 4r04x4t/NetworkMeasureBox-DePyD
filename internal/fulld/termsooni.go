//go:build !router

package fulld

import (
	"context"
	"time"

	"nmb/internal/clock"
	"nmb/internal/ooni"
	"nmb/internal/oonisvc"
	"nmb/internal/web/api/terms"
)

// ooniAskBound bounds one question to nmb-ooni.service (it answers from its own state).
const ooniAskBound = 3 * time.Second

// ooniTerms is the OONI card's parts (package M-13): the consent record in nmbd's state folder
// and the runner's answers over its socket. nmbd only asks; the runner fetches and holds the
// program.
func ooniTerms(st rtrState, socket string, clk clock.Clock) terms.OONIDeps {
	ask := func(op string) (oonisvc.Response, error) {
		ctx, cancel := clk.WithTimeout(context.Background(), ooniAskBound)
		defer cancel()
		return oonisvc.Ask(ctx, socket, op)
	}
	return terms.OONIDeps{
		Version: ooni.PinnedVersion,
		State:   func() terms.OONIState { return ooniTermsState(st, ask) },
		Accept: func(at time.Time, upload bool) error {
			return st.Write(ooni.FileConsent, ooni.MarshalConsent(ooni.Consent{SummaryVersion: ooni.SummaryVersion, At: at, Upload: upload}))
		},
		Prepare: func() error { _, err := ask(oonisvc.OpPrepare); return err },
		Withdraw: func() error {
			if err := st.Remove(ooni.FileConsent); err != nil {
				return err
			}
			_, _ = ask(oonisvc.OpRemove) // the consent is gone: nothing runs; a missing runner holds no program
			return nil
		},
	}
}

// OONIConsent is the stored consent when it is valid for the current summary.
func OONIConsent(st rtrState) (ooni.Consent, bool) {
	b, ok := st.Read(ooni.FileConsent)
	if !ok {
		return ooni.Consent{}, false
	}
	c, err := ooni.ParseConsent(b)
	return c, err == nil && c.Valid()
}

func ooniTermsState(st rtrState, ask func(string) (oonisvc.Response, error)) terms.OONIState {
	var s terms.OONIState
	if c, ok := OONIConsent(st); ok {
		s.Accepted, s.AcceptedAt, s.Upload = true, c.At, c.Upload
	}
	if r, err := ask(oonisvc.OpStatus); err == nil && r.Refused == "" {
		s.Service, s.Program, s.Failure = true, r.Program, r.Failure
	}
	return s
}
