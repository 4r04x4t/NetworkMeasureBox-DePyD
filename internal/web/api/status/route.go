//go:build !router

package status

import (
	"context"
	"encoding/json"
	"net/http"

	"nmb/internal/web/server"
)

// Route id, address and topic (F-04e 4.17 status.get; 4.12 topic status).
const (
	RouteGet  = "status.get"
	pathGet   = "/api/status"
	TopicName = "status"
)

// route: role O, rate r, ?lang accepted (Lang) and ignored: the answer holds no text.
func (v *View) route() server.Route {
	return server.Route{ID: RouteGet, Method: http.MethodGet, Pattern: pathGet, Role: server.RoleOwner,
		Rate: server.RateRead, Lang: true, Handler: v.serveGet}
}

// serveGet answers the last built object. Before the first build: 503 unavailable while the
// box's health is starting; otherwise the view builds once now (a start where Run has not yet
// stepped), so after the start it never answers 503 for that reason.
func (v *View) serveGet(*server.Request) server.Answer {
	b := v.Bytes()
	if b == nil {
		if v.d.Health() == server.HealthStarting {
			return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the status is not built yet"}}
		}
		v.firstBuild()
		b = v.Bytes()
	}
	return server.Answer{Body: json.RawMessage(b)}
}

// firstBuild steps once when nothing was built yet.
func (v *View) firstBuild() {
	v.bmu.Lock()
	built := v.b.built
	v.bmu.Unlock()
	if !built {
		v.Step()
	}
}

// topic: the same bytes as the route, given when they change (the hub keeps at most one a
// second and drops equal values). It waits on the view's signal; nothing is computed per stream.
func (v *View) topic() server.Topic {
	return server.Topic{Name: TopicName, Watch: v.watch}
}

func (v *View) watch(ctx context.Context, emit func(json.RawMessage)) {
	for {
		sig := v.signal()
		if b := v.Bytes(); b != nil {
			emit(b)
		}
		select {
		case <-ctx.Done():
			return
		case <-sig:
		}
	}
}
