//go:build !router

package fulld

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"nmb/internal/speed/rtr"
	"nmb/internal/web/api/terms"
)

// TERMS slice 2: the web page's RTR acceptance is the consent record of --rtr-accept (no second
// store): what one writes the other reads; a version other than RTR's current one is refused;
// withdrawing removes it.
func TestRTRWebTermsShareTheCLIStore(t *testing.T) {
	p := consentPlaces(t)
	addr, pool, bodies := termsServer(t)
	cli := consentDepsAt(p, 0, addr, pool)
	st := rtrState{o: StateOpener{Open: p.openState, Rule: p.fileRule()}}
	web := rtrTermsDeps{st: st, dial: cli.Dial, clk: cli.Clock, engine: cli.Engine}.deps()
	if s := web.State(); s.Accepted || s.Service != "control.test" {
		t.Fatalf("fresh %+v", s)
	}
	tr, err := web.Terms(context.Background())
	if err != nil || tr.Version != 231018 {
		t.Fatalf("%+v %v", tr, err)
	}
	at := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	if err := web.Accept(context.Background(), 231017, at); !errors.Is(err, terms.ErrTermsChanged) || web.State().Accepted {
		t.Fatalf("an older version accepted: %v", err)
	}
	if err := web.Accept(context.Background(), 231018, at); err != nil {
		t.Fatal(err)
	}
	svc, _ := rtr.ParseControlURL("https://control.test")
	if c, ok := rtr.Consent(st, svc); !ok || c.TermsVersion != 231018 || c.AcceptedAt != "2026-12-04T10:00:00Z" {
		t.Fatalf("the engine's reader sees %+v %v", c, ok)
	}
	checkCLISeesWeb(t, cli, web)
	for _, b := range *bodies {
		if bytes.Contains([]byte(b), []byte(`"uuid"`)) {
			t.Fatalf("a client UUID was sent: %s", b)
		}
	}
}

// checkCLISeesWeb: the CLI's withdraw and accept are seen by the web side, and its withdraw by
// the CLI.
func checkCLISeesWeb(t *testing.T, cli RTRConsentDeps, web terms.RTRDeps) {
	t.Helper()
	var out, errOut bytes.Buffer
	if code := RTRConsent(context.Background(), cli, true, &out, &errOut); code != 0 || web.State().Accepted {
		t.Fatalf("the CLI's withdraw is not seen: %d", code)
	}
	if code := RTRConsent(context.Background(), cli, false, &out, &errOut); code != 0 || !web.State().Accepted {
		t.Fatalf("the CLI's accept is not seen: %d", code)
	}
	if err := web.Withdraw(); err != nil || web.State().Accepted {
		t.Fatalf("withdraw %v", err)
	}
}
