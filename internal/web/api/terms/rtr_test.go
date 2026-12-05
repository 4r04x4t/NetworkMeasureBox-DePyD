//go:build !router

package terms_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	area "nmb/internal/web/api/terms"
	"nmb/internal/web/server"
)

type rtrFake struct {
	st      area.RTRState
	current int64
	down    bool
}

func (b *bed) rtrDeps() area.RTRDeps {
	b.rtr = &rtrFake{st: area.RTRState{Service: "c01.netztest.at"}, current: 7}
	f := b.rtr
	return area.RTRDeps{
		State: func() area.RTRState { return f.st },
		Terms: func(context.Context) (area.RTRTerms, error) {
			if f.down {
				return area.RTRTerms{}, errors.New("down")
			}
			return area.RTRTerms{Version: f.current, URL: "https://www.netztest.at/tc"}, nil
		},
		Accept: func(_ context.Context, shown int64, at time.Time) error {
			if shown != f.current {
				return area.ErrTermsChanged
			}
			f.st = area.RTRState{Accepted: true, Service: f.st.Service, Version: shown, URL: "https://www.netztest.at/tc", AcceptedAt: at.UTC().Format(time.RFC3339)}
			return nil
		},
		Withdraw: func() error { f.st = area.RTRState{Service: f.st.Service}; return nil },
	}
}

// TERMS slice 2: the RTR card: owner and CSRF only; the version shown must still be RTR's;
// accept and withdraw write audit lines; nothing accepted by default.
func TestRTRTerms(t *testing.T) {
	b := newBed(t)
	ok := `{"terms_version":7,"current_password":"` + password + `"}`
	if w := b.do("POST", "/api/speed/terms/rtr/accept", ok, true); w.Code < 400 {
		t.Fatal("accepted without a session")
	}
	b.signIn()
	if w := b.do("POST", "/api/speed/terms/rtr/accept", ok, false); errCode(w) != server.CodeCSRF {
		t.Fatalf("without CSRF: %d", w.Code)
	}
	if w := b.do("GET", "/api/speed/terms", "", false); !strings.Contains(w.Body.String(), `"rtr":{"state":"not_accepted"`) {
		t.Fatalf("%s", w.Body)
	}
	if w := b.do("GET", "/api/speed/terms/rtr/terms", "", false); !strings.Contains(w.Body.String(), `"version":7`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for _, body := range []string{`{"terms_version":6,"current_password":"` + password + `"}`, `{"current_password":"` + password + `"}`,
		strings.Replace(ok, password, "wrong", 1), `{"terms_version":0,"current_password":"` + password + `"}`} {
		if w := b.do("POST", "/api/speed/terms/rtr/accept", body, true); w.Code < 400 {
			t.Fatalf("accepted %s", body)
		}
	}
	if b.rtr.st.Accepted || len(b.audits) != 0 {
		t.Fatal("accepted by a refused request")
	}
	if w := b.do("POST", "/api/speed/terms/rtr/accept", ok, true); w.Code != 200 || b.audits[0] != "web_rtr_accept:c01.netztest.at" {
		t.Fatalf("%d %s %v", w.Code, w.Body, b.audits)
	}
	if w := b.do("GET", "/api/speed/terms", "", false); !strings.Contains(w.Body.String(), `"rtr":{"state":"accepted","service":"c01.netztest.at","version":7`) {
		t.Fatalf("%s", w.Body)
	}
	checkRTRWithdraw(t, b)
	b.rtr.down = true
	if w := b.do("GET", "/api/speed/terms/rtr/terms", "", false); errCode(w) != server.CodeUnavailable {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// checkRTRWithdraw: a withdraw needs the typed confirm word, then clears the acceptance with an
// audit line.
func checkRTRWithdraw(t *testing.T, b *bed) {
	t.Helper()
	if w := b.do("POST", "/api/speed/terms/rtr/withdraw", `{"current_password":"`+password+`"}`, true); w.Code < 400 || !b.rtr.st.Accepted {
		t.Fatal("withdrawn without confirm")
	}
	if w := b.do("POST", "/api/speed/terms/rtr/withdraw", `{"confirm":"withdraw","current_password":"`+password+`"}`, true); w.Code != 200 ||
		b.rtr.st.Accepted || b.audits[1] != "web_rtr_withdraw:c01.netztest.at" {
		t.Fatalf("%d %v", w.Code, b.audits)
	}
}
