//go:build !router

package iperf

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"nmb/internal/iperfsrv/ctlproto"
	"nmb/internal/testbed/host"
	"nmb/internal/web/server"
)

func TestMain(m *testing.M) { host.Main(m) }

type rec struct{ got map[string]server.Route }

func (r *rec) Register(rt server.Route) error { r.got[rt.ID] = rt; return nil }

// fakeCtl answers as nmb-iperf3 and records the requests and audits.
type fakeCtl struct {
	sent    []ctlproto.Request
	audited []string
	reply   ctlproto.Reply
	fail    error
}

func (f *fakeCtl) area(t *testing.T) (*Area, map[string]server.Route) {
	t.Helper()
	a, err := New(func(_ context.Context, r ctlproto.Request) (ctlproto.Reply, error) {
		f.sent = append(f.sent, r)
		return f.reply, f.fail
	}, func(ev string, n []string) { f.audited = append(f.audited, ev+":"+n[1]) })
	if err != nil {
		t.Fatal(err)
	}
	r := rec{got: map[string]server.Route{}}
	if err := a.Register(&r); err != nil || len(r.got) != 2 {
		t.Fatal(r.got, err)
	}
	return a, r.got
}

// G3C-16: owner-only routes; the state route takes only on or off.
func TestRoutes(t *testing.T) {
	if _, err := New(nil, nil); err == nil {
		t.Fatal("an area without a call")
	}
	_, routes := (&fakeCtl{}).area(t)
	for id, rt := range routes {
		if rt.Role != server.RoleOwner {
			t.Errorf("%s is not owner only", id)
		}
	}
	if st := routes[RouteState]; st.Method != http.MethodPost || len(st.Body) != 1 || st.Body[0].Kind != server.KindEnum {
		t.Errorf("state route %+v", st)
	}
}

// G3C-17: get formats the server's status (codes kept to their grammar); a dead socket is
// unavailable.
func TestGet(t *testing.T) {
	f := &fakeCtl{reply: ctlproto.Reply{OK: true, Status: &ctlproto.Status{State: "on", Listening: true, Port: 5201, Firewall: "open", LastCode: "Bad Code"}}}
	_, routes := f.area(t)
	ans := routes[RouteGet].Handler(&server.Request{Ctx: context.Background()})
	v, ok := ans.Body.(ctlproto.Status)
	if ans.Err != nil || !ok || !v.Listening || v.Firewall != "open" || v.LastCode != "" || f.sent[0].Verb != ctlproto.VerbStatus {
		t.Fatalf("get: %+v", ans)
	}
	f.fail = errors.New("no socket")
	if ans := routes[RouteGet].Handler(&server.Request{Ctx: context.Background()}); ans.Err == nil || ans.Err.Code != server.CodeUnavailable {
		t.Fatalf("dead socket: %+v", ans)
	}
}

// G3C-18: state passes on or off and audits the change; a refusal keeps its code, unaudited.
func TestState(t *testing.T) {
	f := &fakeCtl{reply: ctlproto.Reply{OK: true, Status: &ctlproto.Status{State: "off"}}}
	a, _ := f.area(t)
	if ans := a.apply(context.Background(), "off"); ans.Err != nil || f.sent[0] != (ctlproto.Request{Verb: ctlproto.VerbSet, State: "off"}) ||
		len(f.audited) != 1 || f.audited[0] != auditEvent+":off" {
		t.Fatalf("state: %+v %v %v", ans, f.sent, f.audited)
	}
	f.reply = ctlproto.Reply{Code: "listen_failed"}
	if ans := a.apply(context.Background(), "on"); ans.Err == nil || ans.Err.Issues[0].Code != "listen_failed" || len(f.audited) != 1 {
		t.Fatalf("refused: %+v", ans)
	}
}
