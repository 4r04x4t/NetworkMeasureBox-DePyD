//go:build !router

package fulld

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"nmb/internal/web/api/terms"
)

type termsFake struct {
	accepted, installed bool
	rtr                 int64
	notes, cmds         []string
}

func (f *termsFake) deps(uid int, answer string) TermsCLIDeps {
	return TermsCLIDeps{UID: uid, Now: func() time.Time { return time.Unix(1, 0) }, In: strings.NewReader(answer),
		OoklaState:  func() terms.OoklaState { return terms.OoklaState{Accepted: f.accepted, Installed: f.installed} },
		OoklaAccept: func(time.Time) error { f.accepted = true; return nil },
		OoklaCommand: func(a string, _, _ io.Writer) int {
			f.cmds = append(f.cmds, a)
			f.installed = a == OoklaInstall
			return 0
		},
		RTR: terms.RTRDeps{State: func() terms.RTRState { return terms.RTRState{Service: "c01.example"} },
			Terms: func(context.Context) (terms.RTRTerms, error) {
				return terms.RTRTerms{Version: 6, URL: "https://t.example/"}, nil
			},
			Accept:   func(_ context.Context, v int64, _ time.Time) error { f.rtr = v; return nil },
			Withdraw: func() error { f.rtr = 0; return nil }},
		OONI: terms.OONIDeps{State: func() terms.OONIState { return terms.OONIState{} }, Version: "v3"},
		Note: func(e, n string) error { f.notes = append(f.notes, e+" "+n); return nil }}
}

// Accept shows the terms, needs "yes", writes the page's record, installs Ookla when missing
// and has the daemon log cli_* lines.
func TestTermsAccept(t *testing.T) {
	var out, errb bytes.Buffer
	f := &termsFake{}
	if Terms(context.Background(), f.deps(0, "no\n"), TermsAccept, EngineOokla, &out, &errb) == 0 || f.accepted {
		t.Fatalf("accepted without yes: %s", errb.String())
	}
	if code := Terms(context.Background(), f.deps(0, "yes\n"), TermsAccept, EngineOokla, &out, &errb); code != 0 || !f.accepted || !f.installed {
		t.Fatalf("code %d %+v %s", code, f, errb.String())
	}
	if !strings.Contains(out.String(), "End User License Agreement") || len(f.notes) != 2 || !strings.HasPrefix(f.notes[0], "cli_ookla_accept ") || !strings.HasPrefix(f.notes[1], "cli_ookla_install ") {
		t.Fatalf("out %q notes %v", out.String(), f.notes)
	}
	if Terms(context.Background(), f.deps(0, "yes\n"), TermsAccept, EngineRTR, &out, &errb) != 0 || f.rtr != 6 {
		t.Fatalf("rtr %d", f.rtr)
	}
	if Terms(context.Background(), f.deps(0, ""), TermsWithdraw, EngineRTR, &out, &errb) != 0 || f.rtr != 0 || f.notes[len(f.notes)-1] != "cli_rtr_withdraw c01.example" {
		t.Fatalf("withdraw %v", f.notes)
	}
}

// Refusals: not root, an unknown engine.
func TestTermsRefusals(t *testing.T) {
	f := &termsFake{}
	var out, errb bytes.Buffer
	if Terms(context.Background(), f.deps(1000, "yes\n"), TermsAccept, EngineOokla, &out, &errb) == 0 || f.accepted || !strings.Contains(errb.String(), "root only") {
		t.Fatal(errb.String())
	}
	if Terms(context.Background(), f.deps(0, "yes\n"), TermsShow, "speedof", &out, &errb) == 0 || !strings.Contains(errb.String(), "unknown engine") {
		t.Fatal(errb.String())
	}
	out.Reset()
	if Terms(context.Background(), f.deps(0, ""), TermsList, "", &out, &errb) != 0 || !strings.Contains(out.String(), "rtr    not_accepted") {
		t.Fatal(out.String())
	}
}
