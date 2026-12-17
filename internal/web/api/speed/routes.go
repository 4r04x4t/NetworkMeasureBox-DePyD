//go:build !router

package speed

import (
	"net/http"

	"nmb/internal/web/server"
)

// Route ids and addresses (F-04e 4.17 with amendments A3 and P6).
const (
	RouteRun       = "speed.run"
	RouteStop      = "speed.stop"
	RouteStopAlias = "speed.stop.cancel" // the alias address of speed.stop (S-01g has no alias rows)
	RouteResults   = "speed.results"

	pathRun     = "/api/speedtest"
	pathStop    = "/api/speedtest/stop"
	pathCancel  = "/api/speedtest/cancel"
	pathResults = "/api/speed/results"
)

// Limits of the inputs.
const (
	maxServerID   = 9_999_999
	maxIfname     = 15 // IFNAMSIZ - 1
	maxCursor     = 64
	defaultLimit  = 20
	maxLimit      = 100
	engineAll     = "all"
	engineIperf3  = "iperf3"
	ifaceAuto     = "auto"
	statusAll     = "all"
	statusOK      = "ok"
	statusError   = "error"
	statusSkipped = "skipped_busy"
)

// engines is the enum of speed.run's engine (F-04e 4.17); librespeed is a value of the setting
// that is also refused as not supported here.
func engines() []string {
	return []string{"ookla", "cloudflare", "fastcom", "rtr", engineIperf3, "librespeed", "ndt7", engineAll}
}

// routes is the area's table: one row per address (REQ-RM-1248).
func (a *Area) routes() []server.Route {
	run := []server.Field{
		{Name: "engine", Kind: server.KindEnum, Enum: engines()},
		{Name: "server_id", Kind: server.KindInt, Min: 1, Max: maxServerID},
		{Name: "interface", Alias: "target_iface", Kind: server.KindStr, Min: 1, Max: maxIfname, Check: ifnameOK},
	}
	results := []server.Field{
		{Name: "limit", Kind: server.KindInt, Min: 1, Max: maxLimit},
		{Name: "cursor", Kind: server.KindStr, Min: 1, Max: maxCursor, Check: cursorChars},
		{Name: "status", Kind: server.KindEnum, Enum: []string{statusOK, statusError, statusAll}},
	}
	return append([]server.Route{
		{ID: RouteRun, Method: http.MethodPost, Pattern: pathRun, Role: server.RoleOwner, Rate: server.RateAction,
			Body: run, Handler: a.serveRun},
		{ID: RouteStop, Method: http.MethodPost, Pattern: pathStop, Role: server.RoleOwner, Rate: server.RateAction,
			Handler: a.serveStop},
		{ID: RouteStopAlias, Method: http.MethodPost, Pattern: pathCancel, Role: server.RoleOwner,
			Rate: server.RateAction, Handler: a.serveStop},
		{ID: "speed.experimental_stop", Method: http.MethodPost, Pattern: "/api/speedtest/experimental/stop", Role: server.RoleOwner,
			Rate: server.RateAction, Handler: a.serveExperimentalStop},
		{ID: RouteResults, Method: http.MethodGet, Pattern: pathResults, Role: server.RoleOwner, Rate: server.RateRead,
			Query: results, Handler: a.serveResults},
	}, a.antiBanRoutes()...)
}

// ifnameOK is the grammar of a Linux interface name: 1..15 bytes, no '/', no space, not . or ..
func ifnameOK(s string) bool {
	if s == "." || s == ".." {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= ' ' || c == '/' || c == ':' || c >= 0x7f {
			return false
		}
	}
	return true
}

// refuse is an answer with one issue on field.
func refuse(code, field, detail string, params map[string]any) server.Answer {
	e := &server.Error{Code: code, Detail: detail, Params: params}
	if field != "" {
		e.Issues = []server.Issue{{Field: field, Code: code}}
		if e.Params == nil {
			e.Params = map[string]any{}
		}
		e.Params["field"] = field
	}
	return server.Answer{Err: e}
}
