//go:build !router

package wifi_test

import (
	"context"
	"strings"
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/websrv"
	area "nmb/internal/web/api/wifi"
)

// The portal routes are the owner's; the foreign page is served only as a sandboxed document,
// and the user's values reach netd but never the audit.
func TestPortalRoutes(t *testing.T) {
	b := &bed{t: t, clk: fake.New(time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC), nil)}
	b.srv = websrv.General(t, b.clk, password, hashRounds)
	a, err := area.New(func(context.Context) (any, error) { return map[string]string{}, nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []area.PortalRequest
	var audits []string
	err = a.WithPortal(func(_ context.Context, r area.PortalRequest) (any, []byte, error) {
		got = append(got, r)
		return map[string]bool{"offered": true}, []byte("<p>terms</p><script>alert(1)</script>"), nil
	}, func(e string, n []string) { audits = append(audits, e+":"+strings.Join(n, ",")) })
	if err != nil || a.Register(b.srv) != nil {
		t.Fatal(err)
	}
	if w := b.do("GET", "/api/wifi/guest/portal/frame", "", false); w.Code == 200 {
		t.Fatal("the frame signed out")
	}
	b.signIn()
	if w := b.do("GET", "/api/wifi/guest/portal/frame", "", false); w.Code != 404 {
		t.Fatalf("no page yet: %d", w.Code)
	}
	if w := b.do("POST", "/api/wifi/guest/portal/page", `{}`, true); w.Code != 200 || strings.Contains(w.Body.String(), "terms") {
		t.Fatalf("page: %d %s", w.Code, w.Body)
	}
	w := b.do("GET", "/api/wifi/guest/portal/frame", "", false)
	csp := w.Header().Get("Content-Security-Policy")
	if w.Code != 200 || !strings.HasPrefix(csp, "sandbox;") || !strings.Contains(csp, "default-src 'none'") ||
		!strings.Contains(csp, "frame-ancestors 'self'") || w.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Fatalf("frame: %d %q", w.Code, csp)
	}
	body := `{"form":0,"values":"{\"room\":\"secret-12\"}","save":true}`
	if w := b.do("POST", "/api/wifi/guest/portal/submit", body, true); w.Code != 200 {
		t.Fatalf("submit: %d %s", w.Code, w.Body)
	}
	if last := got[len(got)-1]; last.Op != "portal.submit" || last.Values["room"] != "secret-12" || !last.Save {
		t.Fatalf("call %+v", last)
	}
	if strings.Contains(strings.Join(audits, " "), "secret") || len(audits) != 2 {
		t.Fatalf("audits %v", audits)
	}
	if w := b.do("POST", "/api/wifi/guest/portal/submit", `{"form":0,"values":"[1]"}`, true); w.Code == 200 {
		t.Fatal("bad values taken")
	}
}
