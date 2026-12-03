//go:build router

package login

import (
	"os"
	"testing"

	"nmb/internal/web/lite"
)

// TestRouterHasNoDefault (package S-01h, brief D4, D10): the router build keeps S-01r's rule. No
// login file means no login, admin included; the general build's default is not compiled in
// (default_full.go carries //go:build !router, and General does not exist here).
func TestRouterHasNoDefault(t *testing.T) {
	b := newBed(t)
	if err := os.Remove(b.path); err != nil {
		t.Fatal(err)
	}
	for _, pw := range []string{"admin", testPassword} {
		if a := b.try(peerA, pw); a.Result != lite.LoginNoLogin {
			t.Fatalf("%q without a login file: %+v", pw, a)
		}
	}
	if b.l.Ready() {
		t.Fatal("ready without a login file")
	}
}
