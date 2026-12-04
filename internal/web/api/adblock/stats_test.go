//go:build !router

package adblock_test

import (
	"strings"
	"testing"
)

// G4b-API: the statistics are the owner's only; a blocker that does not answer is unavailable;
// a client key that is not a hash (an address), a name that is not a DNS name, a share out of
// range and hours past 24 never reach the page.
func TestAdblockStats(t *testing.T) {
	b := newBed(t)
	if w := b.do("GET", "/api/adblock/stats", "", false); w.Code != 401 {
		t.Fatalf("signed out: %d", w.Code)
	}
	b.signIn()
	if w := b.do("GET", "/api/adblock/stats", "", false); w.Code != 503 {
		t.Fatalf("down: %d %s", w.Code, w.Body)
	}
	hours := strings.Repeat(`{"start_ts":1,"queries":2,"blocked":1,"blocked_share":0.5},`, 30)
	b.stats = `{"top_asked":[{"key":"ads.example.com","count":3},{"key":"<script>","count":2}],"top_blocked":[],` +
		`"top_clients":[{"key":"0123456789abcdef","count":3},{"key":"192.168.10.20","count":1}],` +
		`"hours":[` + hours + `{"start_ts":2,"queries":1,"blocked":5,"blocked_share":5}],"estimated":true}`
	w := b.do("GET", "/api/adblock/stats", "", false)
	body := w.Body.String()
	if w.Code != 200 || strings.Contains(body, "script") || strings.Contains(body, "192.168") || strings.Contains(body, `"blocked_share":5`) {
		t.Fatalf("%d %s", w.Code, body)
	}
	if !strings.Contains(body, `"top_clients":[{"key":"0123456789abcdef","count":3}]`) || !strings.Contains(body, `"estimated":true`) ||
		strings.Count(body, `"start_ts":1`) != 23 || !strings.Contains(body, `"top_blocked":[]`) {
		t.Fatalf("rows: %s", body)
	}
}
