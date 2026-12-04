//go:build !router

package adblock_test

import (
	"strings"
	"testing"
)

// G4a-API: a record reaches the blocker checked (CSRF, a parsing address, bounded body); the
// audit never carries the name or the address; the view keeps only records that parse.
func TestAdblockRecords(t *testing.T) {
	b := newBed(t)
	b.signIn()
	if w := b.do("POST", "/api/adblock/records", `{"name":"nas.test","addr":"198.51.100.5","enabled":true}`, false); w.Code != 403 {
		t.Fatalf("no CSRF: %d", w.Code)
	}
	long := strings.Repeat("a.", 120) + "home"
	for _, body := range []string{`{"name":"nas.test","addr":" 198.51.100.5 ","enabled":true}`, `{"name":"` + long + `","addr":"2001:db8::5","enabled":false}`} {
		if w := b.do("POST", "/api/adblock/records", body, true); w.Code != 200 {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	if a := b.acts[0]; a.Verb != "records.set" || a.Name != "nas.test" || a.Addr != "198.51.100.5" || !*a.Enabled {
		t.Fatalf("%+v", a)
	}
	for _, body := range []string{`{"name":"nas.test","addr":"nas","enabled":true}`, `{"name":"nas.test","addr":"192.0.2.1"}`,
		`{"name":"","addr":"192.0.2.1","enabled":true}`, `{"name":"nas.test","addr":"192.0.2.1","enabled":true,"x":1}`} {
		if w := b.do("POST", "/api/adblock/records", body, true); w.Code != 400 {
			t.Errorf("%s: %d", body, w.Code)
		}
	}
	if len(b.acts) != 2 {
		t.Fatal("a bad body reached the blocker")
	}
	for _, a := range b.audits {
		if strings.Contains(a, "nas.test") || strings.Contains(a, "192.168") {
			t.Fatalf("the owner's network in the audit: %v", b.audits)
		}
	}
}

// G4a-API-VIEW: a full refusal is named; the view keeps only records that parse.
func TestAdblockRecordsView(t *testing.T) {
	b := newBed(t)
	b.signIn()
	b.code = "full"
	if w := b.do("POST", "/api/adblock/records", `{"name":"x.test","addr":"192.0.2.1","enabled":true}`, true); w.Code != 400 || !strings.Contains(w.Body.String(), `"full"`) {
		t.Fatalf("full: %d %s", w.Code, w.Body)
	}
	b.status = `{"state":"on","today":{},"records":[{"name":"nas.test","addr":"198.51.100.5"},{"name":"<b>","addr":"192.0.2.1"},{"name":"x.test","addr":"evil"}]}`
	if w := b.do("GET", "/api/adblock", "", false); !strings.Contains(w.Body.String(), `"records":[{"name":"nas.test","addr":"198.51.100.5"}]`) {
		t.Fatalf("view: %s", w.Body)
	}
}
