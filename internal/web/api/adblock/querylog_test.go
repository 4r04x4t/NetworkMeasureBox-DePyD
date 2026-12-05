//go:build !router

package adblock_test

import (
	"fmt"
	"strings"
	"testing"
)

// ADB-LISTS API: the query log is the owner's only; the filters are checked and passed on; an
// entry with a name, type, reason or client that does not parse never reaches the page.
func TestAdblockQueryLog(t *testing.T) {
	b := newBed(t)
	if w := b.do("GET", "/api/adblock/querylog", "", false); w.Code != 401 {
		t.Fatalf("signed out: %d", w.Code)
	}
	b.signIn()
	if w := b.do("GET", "/api/adblock/querylog", "", false); w.Code != 503 {
		t.Fatalf("down: %d", w.Code)
	}
	b.qlog = `[{"ts":5,"client":"0123456789abcdef","name":"ads.example.com","type":"A","blocked":true,"why":"list"},` +
		`{"ts":5,"client":"192.0.2.10","name":"ip.example.com","type":"A","why":"cache"},` +
		`{"ts":5,"client":"<b>","name":"x.example.com","type":"A","why":"cache"},{"ts":5,"name":"<script>","type":"A","why":"cache"},` +
		`{"ts":5,"name":"y.example.com","type":"a b","why":"cache"},{"ts":5,"name":"z.example.com","type":"A","why":"Bad Why"},` +
		`{"ts":6,"name":"w.example.com","type":"AAAA","why":"forwarded"}]`
	w := b.do("GET", "/api/adblock/querylog?client=0123456789abcdef&q=ADS", "", false)
	body := w.Body.String()
	if w.Code != 200 || strings.Count(body, `"ts"`) != 2 || strings.Contains(body, "script") || strings.Contains(body, "<b>") ||
		strings.Contains(body, "192.0.2.10") {
		t.Fatalf("%d %s", w.Code, body)
	}
	if fmt.Sprint(b.filters[len(b.filters)-1]) != "{0123456789abcdef ads}" {
		t.Fatalf("filter: %v", b.filters)
	}
	for _, q := range []string{"client=not-an-ip", "client=192.0.2.10", "client=fe80::1%25eth0", "client=0123456789ABCDEF", "q=" + strings.Repeat("a", 65)} {
		if w := b.do("GET", "/api/adblock/querylog?"+q, "", false); w.Code != 400 {
			t.Errorf("%s: %d", q, w.Code)
		}
	}
}

// ADB-LISTS API: the switch and the patterns need CSRF, take only their kinds, and the audit
// keeps the kind or on/off, never the name or pattern.
func TestAdblockPatternsAndSwitch(t *testing.T) {
	b := newBed(t)
	b.signIn()
	if w := b.do("POST", "/api/adblock/querylog", `{"enabled":false}`, false); w.Code != 403 {
		t.Fatalf("no CSRF: %d", w.Code)
	}
	if w := b.do("POST", "/api/adblock/querylog", `{"enabled":false}`, true); w.Code != 200 {
		t.Fatalf("switch: %d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/api/adblock/rules", `{"kind":"deny_regex","name":"^ads\\.","enabled":true}`, true); w.Code != 200 {
		t.Fatalf("pattern: %d %s", w.Code, w.Body)
	}
	if w := b.do("POST", "/api/adblock/rules", `{"kind":"regex","name":"x","enabled":true}`, true); w.Code != 400 {
		t.Fatalf("kind: %d", w.Code)
	}
	last := b.acts[len(b.acts)-1]
	if last.Verb != "rules.set" || last.Kind != "deny_regex" || last.Name != `^ads\.` || b.acts[len(b.acts)-2].Verb != "querylog.set" {
		t.Fatalf("acts: %+v", b.acts)
	}
	audits := strings.Join(b.audits, "|")
	if strings.Contains(audits, "ads") || !strings.Contains(audits, "web_adblock_querylog_set:adblock.querylog_set,off") {
		t.Fatalf("audit: %s", audits)
	}
	b.status = `{"state":"on","lists":[],"allow_regex":["^ok\\.","<x>"],"deny_regex":["a b"],"query_log":true}`
	body := b.do("GET", "/api/adblock", "", false).Body.String()
	if !strings.Contains(body, `"allow_regex":["^ok\\."]`) || !strings.Contains(body, `"deny_regex":[]`) || !strings.Contains(body, `"query_log":true`) {
		t.Fatalf("view: %s", body)
	}
}
