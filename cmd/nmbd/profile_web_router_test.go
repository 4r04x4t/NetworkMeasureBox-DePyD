//go:build router

package main

import (
	"os"
	"strings"
	"testing"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/speed/iperf3"
	"nmb/internal/web/login"
)

// RTWEB-R13 and S-01r R10: the router build wires the login of internal/web/login on
// /etc/nmb/web-login, root:nmb; the port opens only when that file is in place (routerd:
// TestWebEnabledWithoutLoginStaysClosed, TestNoSecretInLogOrRecord), and the server asks it for a
// session on every request (internal/web/lite: TestEveryRouteNeedsSession).
func TestRouterWebLogin(t *testing.T) {
	d := routerWeb(clock.New(nil, nil))
	if d.UI == nil || d.Listen == nil {
		t.Fatal("the web server is not wired")
	}
	if _, ok := d.Login.(*login.Login); !ok {
		t.Fatalf("the login is %T", d.Login)
	}
	if routerLoginOwner() != (login.Owner{UID: 0, GID: 372}) {
		t.Fatal("the login file's owner changed")
	}
}

// RTWEB2-R10, R7 (brief D2, D3): the page's settings are wired to the data stick's
// mount-checked folder and to nothing else (no stick here: the read says so, and no path below
// /etc is named for them); the ranges are the router engine's (15 s, 4 streams) and a server
// name is refused, because this build wires no resolver. The daemon's settings read is the
// merged one.
func TestRouterWebSettings(t *testing.T) {
	w := routerWeb(clock.New(nil, nil)).Settings
	lim := iperf3.RouterLimits()
	for what, ok := range map[string]bool{
		"a stick opener": w.Stick != nil, "the limits": w.Limits == (speedconf.WebLimits{MaxDuration: 15, MaxStreams: 4}),
		"the engine's streams": int(w.Limits.MaxStreams) == lim.MaxStreams, "the engine's duration": w.Limits.MaxDuration == int64(lim.MaxDuration.Seconds()),
		"the file's owner": w.Rule.UID == routerUID, "the file's mode": w.Rule.Mode == routerStickMode,
	} {
		if !ok {
			t.Errorf("settings store: %s is wrong: %+v", what, w)
		}
	}
	tb := speedconf.NewWebTable(w.Limits)
	for value, code := range map[string]string{"speed.example.net": "name_not_resolved", "192.0.2.7": ""} {
		if _, got := tb.Check("server", value); got != code {
			t.Errorf("server %q: %q, want %q", value, got, code)
		}
	}
	src, err := os.ReadFile("profile_router.go")
	if err != nil {
		t.Fatal(err)
	}
	body := string(src)
	at := strings.Index(body, "func routerWebSettings()")
	if at < 0 {
		t.Fatal("no routerWebSettings")
	}
	fn := body[at : at+strings.Index(body[at:], "\n}\n")]
	for what, ok := range map[string]bool{
		"the stick through routerMount": strings.Contains(fn, "routerMount().Open"), "no path": !strings.Contains(fn, `"/`),
		"not the settings folder": !strings.Contains(fn, "routerConfFolder"),
		"the merged read through the one Reader": strings.Contains(body, "conf := speedconf.NewReader(speedconf.Source{Folder: routerConfFolder, Owner: routerRootUID}, routerWebSettings().Overlay())") &&
			strings.Contains(body, "Config:    conf.Read,"),
		"no other settings read": strings.Count(body, "speedconf.Read") == 0 && strings.Count(body, "speedconf.NewReader") == 1,
	} {
		if !ok {
			t.Errorf("profile_router.go: %s does not hold", what)
		}
	}
}
