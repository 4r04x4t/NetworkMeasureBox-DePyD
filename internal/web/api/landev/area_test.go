//go:build !router

package landev

import (
	"context"
	"errors"
	"testing"

	"nmb/internal/testbed/host"
	"nmb/internal/web/server"
)

func TestMain(m *testing.M) { host.Main(m) }

type rec struct{ got []server.Route }

func (r *rec) Register(rt server.Route) error { r.got = append(r.got, rt); return nil }

// T-G2-10: three routes, all owner only; each sends its own verb; netd's failure is unavailable.
func TestRoutes(t *testing.T) {
	if _, err := New(nil); err == nil {
		t.Fatal("an area without a call")
	}
	var ops []string
	fail := false
	a, _ := New(func(_ context.Context, op string) (any, error) {
		ops = append(ops, op)
		if fail {
			return nil, errors.New("down")
		}
		return op, nil
	})
	var r rec
	if err := a.Register(&r); err != nil || len(r.got) != 3 {
		t.Fatalf("%+v %v", r.got, err)
	}
	for _, rt := range r.got {
		if rt.Role != server.RoleOwner {
			t.Errorf("%s is not owner only", rt.ID)
		}
		if v := rt.Handler(&server.Request{Ctx: context.Background()}).Body; v != rt.ID {
			t.Errorf("%s sent %v", rt.ID, v)
		}
	}
	fail = true
	if ans := r.got[0].Handler(&server.Request{Ctx: context.Background()}); ans.Err == nil || ans.Err.Code != server.CodeUnavailable {
		t.Errorf("failure %+v", ans)
	}
}
