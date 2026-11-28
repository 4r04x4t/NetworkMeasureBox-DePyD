//go:build router

package main

import "testing"

// RTWEB-R13 (owner decision A): the router build wires no login, so its web port cannot open
// whatever nmb.conf says (routerd: TestWebEnabledWithoutLoginStaysClosed). The day S-01's login
// is wired here, this test is changed with it, in that package's review.
func TestRouterWebHasNoLogin(t *testing.T) {
	d := routerWeb()
	if d.UI == nil || d.Listen == nil {
		t.Fatal("the web server is not wired")
	}
	if d.Login != nil {
		t.Fatal("a login is wired: the web port could open; S-01 must also make the server ask for a session")
	}
}
