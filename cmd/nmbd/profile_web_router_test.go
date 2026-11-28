//go:build router

package main

import (
	"testing"

	"nmb/internal/clock"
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
