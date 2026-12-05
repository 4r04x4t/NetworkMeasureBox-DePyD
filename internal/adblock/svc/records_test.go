//go:build !router

package svc

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"strings"
	"testing"
)

// G4-REC-VERB: records are checked, kept across a restart, bounded and removable.
func TestRecordsVerb(t *testing.T) {
	dir := t.TempDir()
	s, _ := newSvc(t, dir)
	yes, no := true, false
	for _, r := range []Request{{Verb: "records.set", Name: "NAS.Test.", Addr: "198.51.100.5", Enabled: &yes},
		{Verb: "records.set", Name: "nas.test", Addr: "2001:db8::5", Enabled: &yes}} {
		if rep := s.Call(r); !rep.OK {
			t.Fatalf("%+v: %+v", r, rep)
		}
	}
	if got := s.h.Policy.Load().Records["nas.test."]; len(got) != 2 {
		t.Fatalf("policy: %v", got)
	}
	again, _ := newSvc(t, dir)
	if fmt.Sprint(again.Status().Records) != "[{nas.test 198.51.100.5} {nas.test 2001:db8::5}]" {
		t.Fatalf("not kept: %v", again.Status().Records)
	}
	for _, r := range []Request{{Verb: "records.set", Name: "x.test", Addr: "0.0.0.0", Enabled: &yes},
		{Verb: "records.set", Name: "x.test", Addr: "224.0.0.1", Enabled: &yes}, {Verb: "records.set", Name: "x.test", Addr: "fe80::1%eth0", Enabled: &yes},
		{Verb: "records.set", Name: "a b", Addr: "192.0.2.1", Enabled: &yes}, {Verb: "records.set", Name: "x.test", Addr: "192.0.2.1"}} {
		if rep := s.Call(r); rep.Code != "invalid" {
			t.Errorf("%+v: %+v", r, rep)
		}
	}
	for i := range MaxRecords {
		s.Call(Request{Verb: "records.set", Name: fmt.Sprintf("h%d.test", i), Addr: "192.0.2.1", Enabled: &yes})
	}
	if rep := s.Call(Request{Verb: "records.set", Name: "over.test", Addr: "192.0.2.1", Enabled: &yes}); rep.Code != "full" {
		t.Fatalf("bound: %+v", rep)
	}
	if rep := s.Call(Request{Verb: "records.set", Name: "nas.test", Addr: "2001:db8::5", Enabled: &no}); !rep.OK || len(s.Status().Records) != MaxRecords-1 {
		t.Fatal("remove")
	}
}

// G4-OWNER: guest segments are served but are not owner segments; nothing known is no owner.
func TestOwnerSegments(t *testing.T) {
	var o owners
	if o.owner(netip.MustParseAddr("198.51.100.2")) {
		t.Fatal("fail closed")
	}
	l := LAN{Link: "br-lan", Addr: "198.51.100.1/24", Segments: []Segment{{Link: "wlan1", Addr: "203.0.113.1/24", Role: RoleGuest},
		{Link: "wlan0", Addr: "192.0.2.1/24"}}}
	o.set(l, true)
	for a, want := range map[string]bool{"198.51.100.2": true, "203.0.113.2": false, "192.0.2.2": true, "2001:db8::1": false} {
		if o.owner(netip.MustParseAddr(a)) != want {
			t.Errorf("%s", a)
		}
	}
}

// G4a-BOUND: one name takes at most maxRecordAddrs addresses; a refused segment list gives no
// owner segment beyond the LAN (no index can shift a guest segment into the owner's).
func TestRecordBoundsAndRefusedSegments(t *testing.T) {
	var rs []Record
	for i := range maxRecordAddrs + 1 {
		r, _ := recordOK(Record{Name: "nas.test", Addr: fmt.Sprintf("192.0.2.%d", i+1)})
		if code := editRecords(&rs, r, true); (code == "full") != (i == maxRecordAddrs) {
			t.Fatalf("%d: %q", i, code)
		}
	}
	l := LAN{Link: "br-lan", Addr: "198.51.100.1/24", Segments: []Segment{{Link: "wlan0", Addr: "bad"}, {Link: "wlan1", Addr: "192.0.2.1/24"}}}
	if got := l.ownerSegments(); got != nil {
		t.Fatalf("refused list gave %v", got)
	}
}

// G4b-VERB: "stats" answers the handler's report; no client address is in it.
func TestStatsVerb(t *testing.T) {
	s, clk := newSvc(t, t.TempDir())
	s.h.Query.Note("ads.example.", true, netip.MustParseAddr("192.168.10.20"), clk.Wall())
	rep := s.Call(Request{Verb: "stats"})
	if !rep.OK || rep.Stats == nil || len(rep.Stats.TopBlocked) != 1 || len(rep.Stats.Hours) != 1 {
		t.Fatalf("%+v", rep)
	}
	if b, _ := json.Marshal(rep); strings.Contains(string(b), "192.168") {
		t.Fatalf("address in the reply: %s", b)
	}
}
