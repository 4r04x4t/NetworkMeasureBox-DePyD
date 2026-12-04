//go:build !router

package adblock_test

import (
	"strings"
	"testing"
)

// G4c-API: a list is switched with CSRF and a checked preset id; the view shows "active" only for
// an enabled list, and the count of lists in use leaves out a list switched off.
func TestAdblockListActive(t *testing.T) {
	b := newBed(t)
	b.signIn()
	if w := b.do("POST", "/api/adblock/lists/active", `{"preset":"adaway","enabled":false}`, false); w.Code != 403 {
		t.Fatalf("no CSRF: %d", w.Code)
	}
	if w := b.do("POST", "/api/adblock/lists/active", `{"preset":"adaway","enabled":false}`, true); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if a := b.acts[0]; a.Verb != "lists.active" || a.Preset != "adaway" || *a.Enabled {
		t.Fatalf("%+v", a)
	}
	for _, body := range []string{`{"preset":"../x","enabled":true}`, `{"preset":"adaway"}`} {
		if w := b.do("POST", "/api/adblock/lists/active", body, true); w.Code != 400 {
			t.Errorf("%s: %d", body, w.Code)
		}
	}
	b.status = `{"state":"on","today":{},"lists":[{"id":"adaway","enabled":true,"active":false},{"id":"yoyo","enabled":true,"active":true},` +
		`{"id":"x","enabled":false,"active":true}]}`
	body := b.do("GET", "/api/adblock", "", false).Body.String()
	if !strings.Contains(body, `"lists_enabled":1`) || !strings.Contains(body, `{"id":"x","name":"","licence":"","terms":"","enabled":false,"active":false`) {
		t.Fatalf("view: %s", body)
	}
}
