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
	if _, err := New(nil, nil); err == nil {
		t.Fatal("an area without a read")
	}
	fail := false
	a, err := New(func(context.Context) (any, error) {
		if fail {
			return nil, errors.New("down")
		}
		return map[string]string{"state": "ok"}, nil
	}, nil)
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

// With the station verbs: scan without a password, connect and disconnect with it, all POST,
// owner only, action-rated; netd's failure is unavailable.
func TestStationRoutes(t *testing.T) {
	var ops []string
	fail := false
	a, err := New(func(context.Context) (any, error) { return nil, nil }, func(_ context.Context, op string) (any, error) {
		ops = append(ops, op)
		if fail {
			return nil, errors.New("down")
		}
		return map[string]string{"station": op}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var r rec
	if err := a.Register(&r); err != nil || len(r.got) != 4 {
		t.Fatalf("%d routes %v", len(r.got), err)
	}
	checkStationRoutes(t, r.got[1:])
	ctx := context.Background()
	if v, ok := r.got[1].Handler(&server.Request{Ctx: ctx}).Body.(map[string]string); !ok || v["station"] != RouteScan {
		t.Errorf("scan answer %+v", v)
	}
	fail = true
	if ans := r.got[1].Handler(&server.Request{Ctx: ctx}); ans.Err == nil || ans.Err.Code != server.CodeUnavailable {
		t.Errorf("failure %+v", ans)
	}
	if len(ops) != 2 {
		t.Errorf("ops %v", ops)
	}
}

// checkStationRoutes: scan without a password, connect and disconnect with it, all POST, owner
// only, action-rated.
func checkStationRoutes(t *testing.T, got []server.Route) {
	t.Helper()
	want := map[string][2]string{RouteScan: {"/api/wifi/scan", ""}, RouteConnect: {"/api/wifi/connect", memberPassword},
		RouteDisconnect: {"/api/wifi/disconnect", memberPassword}}
	for _, rt := range got {
		w := want[rt.ID]
		pw := ""
		if len(rt.Body) == 1 && rt.Body[0].Required {
			pw = rt.Body[0].Name
		}
		if rt.Pattern != w[0] || pw != w[1] || rt.Method != http.MethodPost || rt.Role != server.RoleOwner || rt.Rate != server.RateAction {
			t.Errorf("route %+v", rt)
		}
	}
}
