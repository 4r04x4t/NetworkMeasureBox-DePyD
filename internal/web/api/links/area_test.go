//go:build !router

package links

import (
	"net/http"
	"testing"

	"nmb/internal/web/server"
)

type rec struct{ got []server.Route }

func (r *rec) Register(rt server.Route) error { r.got = append(r.got, rt); return nil }

// links.list is one GET for the owner only, read-rated, and answers the view it is given.
func TestLinksRoute(t *testing.T) {
	if _, err := New(nil); err == nil {
		t.Fatal("an area without a view source")
	}
	a, err := New(func() View { return View{State: StateOK, Links: []Link{{Name: "v0"}}} })
	if err != nil {
		t.Fatal(err)
	}
	var r rec
	if err := a.Register(&r); err != nil || len(r.got) != 1 {
		t.Fatalf("%+v %v", r.got, err)
	}
	rt := r.got[0]
	if rt.ID != RouteList || rt.Method != http.MethodGet || rt.Role != server.RoleOwner || rt.Rate != server.RateRead || rt.Pattern != "/api/links" {
		t.Errorf("route %+v", rt)
	}
	if v, ok := rt.Handler(&server.Request{}).Body.(View); !ok || v.Links[0].Name != "v0" {
		t.Errorf("answer %+v", v)
	}
}
