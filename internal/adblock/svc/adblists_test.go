//go:build !router

package svc

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"testing"

	"github.com/miekg/dns"

	"nmb/internal/adblock/match"
	"nmb/internal/adblock/serve"
)

// ADB-LISTS 1 and 2: own names with a wildcard, patterns of both kinds; kept across a restart,
// removable, and every refusal changes nothing.
func TestOwnListsAndRegex(t *testing.T) {
	dir := t.TempDir()
	s, _ := newSvc(t, dir)
	yes, no := true, false
	for _, r := range []Request{{Verb: "rules.set", Kind: "deny", Name: "*.Ads.Example.com", Enabled: &yes},
		{Verb: "rules.set", Kind: "allow_regex", Name: `^ok\.`, Enabled: &yes}, {Verb: "rules.set", Kind: "deny_regex", Name: `track[0-9]+`, Enabled: &yes}} {
		if rep := s.Call(r); !rep.OK {
			t.Fatalf("%+v: %+v", r, rep)
		}
	}
	again, _ := newSvc(t, dir)
	st := again.Status()
	if fmt.Sprint(st.Deny, st.AllowRx, st.DenyRx) != `[ads.example.com] [^ok\.] [track[0-9]+]` {
		t.Fatalf("not kept: %v %v %v", st.Deny, st.AllowRx, st.DenyRx)
	}
	for _, r := range []Request{{Verb: "rules.set", Kind: "deny_regex", Name: "(", Enabled: &yes},
		{Verb: "rules.set", Kind: "deny_regex", Name: strings.Repeat("a", match.MaxRegexLen+1), Enabled: &yes},
		{Verb: "rules.set", Kind: "deny_regex", Name: "a b", Enabled: &yes}, {Verb: "rules.set", Kind: "deny_regex", Name: "x"},
		{Verb: "rules.set", Kind: "deny", Name: "*.com", Enabled: &yes}, {Verb: "rules.set", Kind: "deny", Name: "a.*.example.com", Enabled: &yes},
		{Verb: "rules.set", Kind: "block", Name: "a.example.com", Enabled: &yes}, {Verb: "querylog.set"}} {
		if rep := s.Call(r); rep.OK || rep.Code != "invalid" {
			t.Errorf("%+v: %+v", r, rep)
		}
	}
	if rep := s.Call(Request{Verb: "rules.set", Kind: "deny_regex", Name: `track[0-9]+`, Enabled: &no}); !rep.OK || len(s.Status().DenyRx) != 0 {
		t.Fatal("remove")
	}
}

// The total program size bounds the work per query: a pattern past it is refused as full.
func TestRegexBounds(t *testing.T) {
	s, _ := newSvc(t, t.TempDir())
	yes := true
	full := ""
	for i := 0; i < 2*match.MaxRegex && full == ""; i++ {
		full = s.Call(Request{Verb: "rules.set", Kind: "deny_regex", Name: fmt.Sprintf(`[a-z]{1,30}x%d`, i), Enabled: &yes}).Code
	}
	if full != "full" || regexCost(s.st) > match.MaxRegexCost {
		t.Fatalf("no bound: %q cost %d", full, regexCost(s.st))
	}
}

// ADB-LISTS 4 and 3: the never-block names and patterns win over every block, and the query log
// keeps each query with its anonymous client code, outcome and reason; switched off it keeps nothing.
func TestOrderAndQueryLog(t *testing.T) {
	s, _ := newSvc(t, t.TempDir())
	yes, no := true, false
	for _, r := range []Request{{Verb: "rules.set", Kind: "deny", Name: "example.com", Enabled: &yes},
		{Verb: "rules.set", Kind: "allow", Name: "*.ok.example.com", Enabled: &yes},
		{Verb: "rules.set", Kind: "allow_regex", Name: `^keep`, Enabled: &yes}, {Verb: "rules.set", Kind: "deny_regex", Name: `keep|zzz`, Enabled: &yes}} {
		if rep := s.Call(r); !rep.OK {
			t.Fatalf("%+v", r)
		}
	}
	from := netip.MustParseAddr("192.0.2.10")
	for _, n := range []string{"a.example.com.", "x.ok.example.com.", "keep.example.com.", "zzz.example.org."} {
		ask(s, n, from)
	}
	got := s.Call(Request{Verb: "querylog"}).QueryLog
	want := "zzz.example.org true deny_regex|keep.example.com false allow_regex|x.ok.example.com false allow|a.example.com true deny"
	if line(got) != want || got[0].Client != s.h.Query.ClientCode(from) || got[0].Client == "" || got[0].Type != "A" {
		t.Fatalf("log: %s %+v", line(got), got)
	}
	if f := s.Call(Request{Verb: "querylog", Q: "KEEP"}).QueryLog; len(f) != 1 || f[0].Name != "keep.example.com" {
		t.Fatalf("name filter: %+v", f)
	}
	if f := s.Call(Request{Verb: "querylog", Addr: from.String()}).QueryLog; len(f) != 0 {
		t.Fatalf("found by address: %+v", f)
	}
	if f := s.Call(Request{Verb: "querylog", Addr: s.h.Query.ClientCode(netip.MustParseAddr("192.0.2.11"))}).QueryLog; len(f) != 0 {
		t.Fatalf("client filter: %+v", f)
	}
	if rep := s.Call(Request{Verb: "querylog.set", Enabled: &no}); !rep.OK || s.Status().QueryLog {
		t.Fatal("off")
	}
	ask(s, "a.example.com.", from)
	if f := s.Call(Request{Verb: "querylog"}).QueryLog; len(f) != 0 {
		t.Fatalf("kept while off: %+v", f)
	}
}

func ask(s *Service, name string, from netip.Addr) {
	m := new(dns.Msg)
	m.SetQuestion(name, dns.TypeA)
	raw, _ := m.Pack()
	s.h.AnswerFrom(context.Background(), raw, false, from)
}

func line(es []serve.LogEntry) string {
	var out []string
	for _, e := range es {
		out = append(out, fmt.Sprint(e.Name, " ", e.Blocked, " ", e.Why))
	}
	return strings.Join(out, "|")
}
