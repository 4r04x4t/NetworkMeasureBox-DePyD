//go:build !router

package wifi

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"nmb/internal/testbed/host"
	"nmb/internal/web/server"
)

func TestMain(m *testing.M) { host.Main(m) }

type rec struct{ got []server.Route }

func (r *rec) Register(rt server.Route) error { r.got = append(r.got, rt); return nil }

// wifi.status is one GET for the owner only, read-rated; netd's failure is unavailable.
func TestWifiRoute(t *testing.T) {
	if _, err := New(nil); err == nil {
		t.Fatal("an area without a read")
	}
	fail := false
	a, err := New(func(context.Context) (any, error) {
		if fail {
			return nil, errors.New("down")
		}
		return map[string]string{"state": "ok"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var r rec
	if err := a.Register(&r); err != nil || len(r.got) != 1 {
		t.Fatalf("%+v %v", r.got, err)
	}
	rt := r.got[0]
	if rt.ID != RouteStatus || rt.Method != http.MethodGet || rt.Role != server.RoleOwner || rt.Rate != server.RateRead || rt.Pattern != "/api/wifi" {
		t.Errorf("route %+v", rt)
	}
	ctx := context.Background()
	if v, ok := rt.Handler(&server.Request{Ctx: ctx}).Body.(map[string]string); !ok || v["state"] != "ok" {
		t.Errorf("answer %+v", v)
	}
	fail = true
	if ans := rt.Handler(&server.Request{Ctx: ctx}); ans.Err == nil || ans.Err.Code != server.CodeUnavailable {
		t.Errorf("failure %+v", ans)
	}
}
