package routerd

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"nmb/internal/rcfgspool"
	tclock "nmb/internal/testbed/clock"
	"nmb/internal/web/lite"
)

type fakeHelper struct {
	calls  int
	action string
	fields []rcfgspool.Field
	answer rcfgspool.Answer
	err    error
}

func (f *fakeHelper) ask(_ context.Context, action string, fields []rcfgspool.Field) (rcfgspool.Answer, error) {
	f.calls++
	f.action = action
	f.fields = append([]rcfgspool.Field(nil), fields...)
	return f.answer, f.err
}

func newTestRouter(t *testing.T, h *fakeHelper) (*routerCfg, *tclock.FakeClock) {
	t.Helper()
	clk := tclock.New(testStart(), nil)
	return newRouterCfg(clk, h.ask), clk
}

func loginOK() lite.LoginAnswer  { return lite.LoginAnswer{Result: lite.LoginOK} }
func loginBad() lite.LoginAnswer { return lite.LoginAnswer{Result: lite.LoginFailed} }

func TestRouterShowMapsLists(t *testing.T) {
	h := &fakeHelper{answer: rcfgspool.Answer{Lines: []string{"wifi_on=1", "lease=1 a 10.0.0.2 pc", "lease=2 b 10.0.0.3 tv", "log=x=y"}}}
	rc, _ := newTestRouter(t, h)
	ans := rc.Do(lite.RouterRequest{Kind: lite.RouterShow})
	body, _ := ans.Body.(map[string]any)
	leases, _ := body["lease"].([]string)
	logs, _ := body["log"].([]string)
	if ans.Code != "" || body["wifi_on"] != "1" || len(leases) != 2 || len(logs) != 1 || logs[0] != "x=y" || h.action != "show" {
		t.Fatalf("answer %+v", ans)
	}
}

func TestRouterApplyChecksAreaFieldsAndPassword(t *testing.T) {
	h := &fakeHelper{}
	rc, clk := newTestRouter(t, h)
	if a := rc.Do(lite.RouterRequest{Kind: lite.RouterApply, Area: "shell", Confirm: loginOK}); a.Code != lite.ActBadForm {
		t.Fatalf("unknown area: %+v", a)
	}
	a := rc.Do(lite.RouterRequest{Kind: lite.RouterApply, Area: "system", Fields: []lite.Field{{Name: "pass", Value: "x"}}, Confirm: loginOK})
	if a.Code != lite.ActInvalid || a.Field != "pass" {
		t.Fatalf("field of another area: %+v", a)
	}
	a = rc.Do(lite.RouterRequest{Kind: lite.RouterApply, Area: "system", Fields: []lite.Field{{Name: "hostname", Value: "nmb"}}, Confirm: loginBad})
	if a.Login == nil || h.calls != 0 {
		t.Fatalf("wrong password reached the helper: %+v calls %d", a, h.calls)
	}
	clk.Advance(routerChangeGap)
	a = rc.Do(lite.RouterRequest{Kind: lite.RouterApply, Area: "system", Fields: []lite.Field{{Name: "hostname", Value: "nmb"}}, Confirm: loginOK})
	if a.Code != "" || h.action != "system" || len(h.fields) != 1 || h.fields[0].Value != "nmb" {
		t.Fatalf("change: %+v %+v", a, h)
	}
	if a := rc.Do(lite.RouterRequest{Kind: lite.RouterApply, Area: "system", Confirm: loginOK}); a.Code != lite.ActRateLimited {
		t.Fatalf("second change at once: %+v", a)
	}
}

func TestRouterHelperCodes(t *testing.T) {
	for _, tc := range []struct {
		answer rcfgspool.Answer
		err    error
		code   string
	}{
		{rcfgspool.Answer{Code: rcfgspool.CodeInvalid, Lines: []string{"field=ssid", "reason=bad"}}, nil, lite.ActInvalid},
		{rcfgspool.Answer{Code: rcfgspool.CodeBusy}, nil, lite.ActAlreadyAsked},
		{rcfgspool.Answer{Code: rcfgspool.CodeBad}, nil, lite.ActBadForm},
		{rcfgspool.Answer{Code: rcfgspool.CodeFailed}, nil, lite.ActStoreFailed},
		{rcfgspool.Answer{}, errors.New("down"), lite.ActUnavailable},
	} {
		h := &fakeHelper{answer: tc.answer, err: tc.err}
		rc, _ := newTestRouter(t, h)
		a := rc.Do(lite.RouterRequest{Kind: lite.RouterConfirm})
		if a.Code != tc.code || h.action != "confirm" {
			t.Fatalf("%+v: got %+v, want %s", tc.answer, a, tc.code)
		}
		if tc.code == lite.ActInvalid && (a.Field != "ssid" || a.Reason != "bad") {
			t.Fatalf("invalid without field and reason: %+v", a)
		}
	}
}

func TestRouterOneAtATime(t *testing.T) {
	h := &fakeHelper{}
	rc, _ := newTestRouter(t, h)
	if _, ok := rc.enter(false); !ok {
		t.Fatal("first enter refused")
	}
	if a := rc.Do(lite.RouterRequest{Kind: lite.RouterShow}); a.Code != lite.ActBusy || h.calls != 0 {
		t.Fatalf("second request while busy: %+v", a)
	}
	rc.leave()
}

// BenchmarkRouterShowAnswer: the heap of the largest show answer (64 leases, 40 log lines of
// 200 bytes) as nmbd maps and encodes it (RTUI3 memory per page).
func BenchmarkRouterShowAnswer(b *testing.B) {
	lines := []string{"wifi_on=1", "wifi_ssid=Home"}
	for range 64 {
		lines = append(lines, "lease=1765000000 aa:bb:cc:dd:ee:ff 192.168.100.100 a-device-name")
	}
	for range 40 {
		lines = append(lines, "log="+strings.Repeat("x", 200))
	}
	b.ReportAllocs()
	for b.Loop() {
		a := routerAnswer(rcfgspool.Answer{Lines: lines})
		if _, err := json.Marshal(a.Body); err != nil {
			b.Fatal(err)
		}
	}
}
