//go:build !router

package svc

import "testing"

// G4c-ACTIVE: a list switched off keeps its download and its place but leaves the policy; on
// again it blocks without a new download; the switch survives a restart; a list not enabled is
// not found.
func TestListActive(t *testing.T) {
	dir := t.TempDir()
	s, _ := newSvc(t, dir)
	yes, no := true, false
	s.mu.Lock()
	s.st.Lists = []ListState{{ID: "adaway", LastOK: 1, Names: 1}}
	s.mu.Unlock()
	if err := s.Store.SaveNames("adaway", []string{"ads.example"}); err != nil {
		t.Fatal(err)
	}
	s.rebuild()
	blocked := func(s *Service) bool { b, _ := s.h.Policy.Load().Rules.Decide("ads.example."); return b }
	if !blocked(s) || !s.Status().Lists[0].Active {
		t.Fatal("not blocking")
	}
	if rep := s.Call(Request{Verb: "lists.active", Preset: "adaway", Enabled: &no}); !rep.OK || blocked(s) {
		t.Fatalf("off: %+v", rep)
	}
	v := s.Status().Lists[0]
	if !v.Enabled || v.Active || v.Names != 1 {
		t.Fatalf("view: %+v", v)
	}
	again, _ := newSvc(t, dir)
	if blocked(again) || again.Status().Lists[0].Active {
		t.Fatal("the switch was not kept")
	}
	if rep := s.Call(Request{Verb: "lists.active", Preset: "adaway", Enabled: &yes}); !rep.OK || !blocked(s) {
		t.Fatal("on again")
	}
	for _, c := range []struct {
		r    Request
		want string
	}{{Request{Verb: "lists.active", Preset: "yoyo", Enabled: &yes}, "not_found"},
		{Request{Verb: "lists.active", Preset: "nope", Enabled: &yes}, "invalid"}, {Request{Verb: "lists.active", Preset: "adaway"}, "invalid"}} {
		if rep := s.Call(c.r); rep.Code != c.want {
			t.Errorf("%+v: %+v", c.r, rep)
		}
	}
}
