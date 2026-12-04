//go:build !router

package terms_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	area "nmb/internal/web/api/terms"
	"nmb/internal/web/server"
)

type ooniFake struct {
	st       area.OONIState
	prepared int
	down     bool
}

func (b *bed) ooniDeps() area.OONIDeps {
	b.ooni = &ooniFake{}
	f := b.ooni
	return area.OONIDeps{
		Version: "v3.31.1",
		State: func() area.OONIState {
			s := f.st
			s.Service = !f.down
			return s
		},
		Accept: func(at time.Time, upload bool) error {
			f.st.Accepted, f.st.AcceptedAt, f.st.Upload, f.st.Program = true, at, upload, "absent"
			return nil
		},
		Prepare: func() error {
			if f.down {
				return errors.New("no runner")
			}
			f.prepared++
			f.st.Program = "ready"
			return nil
		},
		Withdraw: func() error { f.st = area.OONIState{Program: "absent"}; return nil },
	}
}

const (
	ooniPath = "/api/speed/terms/ooni/"
	ooniOK   = `{"risks":true,"current_password":"` + password + `"}`
)

// M-13: owner and CSRF only; nothing is accepted without the risks ticked and the password;
// the state is not_accepted by default and the program is never fetched before the consent.
func TestOONIConsentRefusals(t *testing.T) {
	b := newBed(t)
	if w := b.do("POST", ooniPath+"accept", ooniOK, true); w.Code < 400 {
		t.Fatal("accepted without a session")
	}
	b.signIn()
	if w := b.do("GET", "/api/speed/terms", "", false); !strings.Contains(w.Body.String(), `"ooni":{"state":"not_accepted","version":"v3.31.1","upload":false,"service":"ok"`) {
		t.Fatalf("%s", w.Body)
	}
	if w := b.do("POST", ooniPath+"accept", ooniOK, false); errCode(w) != server.CodeCSRF {
		t.Fatalf("without CSRF: %d", w.Code)
	}
	for _, body := range []string{
		`{"risks":false,"current_password":"` + password + `"}`,
		`{"current_password":"` + password + `"}`,
		`{"risks":true,"current_password":"wrong"}`,
		`{"risks":true,"upload":"yes","current_password":"` + password + `"}`,
	} {
		if w := b.do("POST", ooniPath+"accept", body, true); w.Code < 400 {
			t.Errorf("%s: %d", body, w.Code)
		}
	}
	if w := b.do("POST", ooniPath+"install", `{"current_password":"`+password+`"}`, true); errCode(w) != "terms_required" {
		t.Fatalf("install before consent: %d %s", w.Code, w.Body)
	}
	if b.ooni.st.Accepted || b.ooni.prepared != 0 || len(b.audits) != 0 {
		t.Fatalf("a refused request acted: %+v %d %v", b.ooni.st, b.ooni.prepared, b.audits)
	}
}

// M-13: accept without the upload tick: upload stays off; the program is fetched; withdraw
// removes the consent and the program.
func TestOONIAcceptUploadOffWithdraw(t *testing.T) {
	b := newBed(t)
	b.signIn()
	if w := b.do("POST", ooniPath+"accept", ooniOK, true); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if b.ooni.st.Upload || b.ooni.prepared != 1 {
		t.Fatalf("%+v %d", b.ooni.st, b.ooni.prepared)
	}
	w := b.do("GET", "/api/speed/terms", "", false)
	if !strings.Contains(w.Body.String(), `"state":"installed"`) || !strings.Contains(w.Body.String(), `"upload":false`) {
		t.Fatalf("%s", w.Body)
	}
	wd := `{"confirm":"withdraw","current_password":"` + password + `"}`
	if w := b.do("POST", ooniPath+"withdraw", wd, true); w.Code != 200 || b.ooni.st.Accepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	want := []string{"web_ooni_accept:v3.31.1,no_upload", "web_ooni_withdraw:v3.31.1"}
	if strings.Join(b.audits, " ") != strings.Join(want, " ") {
		t.Fatalf("%v", b.audits)
	}
}

// M-13: the upload is its own opt-in; without the runner the consent is kept and the card says
// the service is missing.
func TestOONIUploadOptInAndNoRunner(t *testing.T) {
	b := newBed(t)
	b.signIn()
	b.ooni.down = true
	body := `{"risks":true,"upload":true,"current_password":"` + password + `"}`
	if w := b.do("POST", ooniPath+"accept", body, true); w.Code != 200 || !b.ooni.st.Upload {
		t.Fatalf("%d %s %+v", w.Code, w.Body, b.ooni.st)
	}
	w := b.do("GET", "/api/speed/terms", "", false)
	if !strings.Contains(w.Body.String(), `"state":"accepted"`) || !strings.Contains(w.Body.String(), `"service":"missing"`) {
		t.Fatalf("%s", w.Body)
	}
	if w := b.do("POST", ooniPath+"install", `{"current_password":"`+password+`"}`, true); errCode(w) != server.CodeUnavailable {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
