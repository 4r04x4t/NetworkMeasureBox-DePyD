package routerd

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/rcfgspool"
	"nmb/internal/web/lite"
)

// The router settings of the web page (package RTUI3): Wi-Fi, guest Wi-Fi, WAN, LAN and system,
// changed by root's helper /usr/libexec/nmb-rcfg through its spool (internal/rcfgspool). Like the
// speed actions (webactions.go) they run on the web connection's goroutine, never in the loop.
// What bounds them, in this order: one request at a time (busy); reads (show, confirm) at least
// routerReadGap apart; a change of an area: the area's own field names only, at least
// routerChangeGap apart and at most routerChangesPerHour, then the password, then the helper.
// The helper checks every value by its own rules (root's side is the boundary); its answer never
// holds a Wi-Fi key or PPPoE password, and nothing here logs a field's value.

const (
	routerReadGap        = 500 * time.Millisecond
	routerChangeGap      = 5 * time.Second
	routerChangesPerHour = 30
	routerAskTime        = 20 * time.Second
)

// routerArea is the fields of an area (the helper's request names); false: no such area. A
// switch, not a map: a map literal costs the router build more code.
func routerArea(area string) ([]string, bool) {
	switch area {
	case "wifi":
		return []string{"on", "ssid", "key", "enc", "channel", "country"}, true
	case "guest":
		return []string{"on", "ssid", "key"}, true
	case "wan":
		return []string{"proto", "ip", "mask", "gw", "dns", "user", "pass", "nat"}, true
	case "lan":
		return []string{"proto", "ip", "mask", "dhcp", "start", "limit"}, true
	case "system":
		return []string{"hostname", "zone"}, true
	case "reboot":
		return nil, true
	}
	return nil, false
}

type routerAsk func(ctx context.Context, action string, fields []rcfgspool.Field) (rcfgspool.Answer, error)

// routerCfg is lite.Router for the daemon.
type routerCfg struct {
	clk     clock.Clock
	from    clock.Mono
	ask     routerAsk
	mu      sync.Mutex
	busy    bool
	reads   rate
	changes rate
}

func newRouterCfg(clk clock.Clock, ask routerAsk) *routerCfg {
	return &routerCfg{clk: clk, from: clk.Mono(), ask: ask,
		reads:   rate{gap: routerReadGap, window: routerReadGap, most: 1},
		changes: rate{gap: routerChangeGap, window: time.Hour, most: routerChangesPerHour}}
}

// Fields are every area's field names (lite.Router).
func (rc *routerCfg) Fields() []string {
	return []string{"on", "ssid", "key", "enc", "channel", "country", "proto", "ip", "mask", "gw", "dns",
		"user", "pass", "nat", "dhcp", "start", "limit", "hostname", "zone"}
}

// Do runs one request (lite.Router).
func (rc *routerCfg) Do(r lite.RouterRequest) lite.ActionAnswer {
	action := "show"
	var fields []rcfgspool.Field
	switch r.Kind {
	case lite.RouterConfirm:
		action = "confirm"
	case lite.RouterApply:
		names, ok := routerArea(r.Area)
		if !ok {
			return lite.ActionAnswer{Code: lite.ActBadForm}
		}
		for _, f := range r.Fields {
			if !slices.Contains(names, f.Name) {
				return lite.ActionAnswer{Code: lite.ActInvalid, Field: f.Name, Reason: "not_in_area"}
			}
			fields = append(fields, rcfgspool.Field{Name: f.Name, Value: f.Value})
		}
		action = r.Area
	}
	if ans, ok := rc.enter(r.Kind == lite.RouterApply); !ok {
		return ans
	}
	defer rc.leave()
	if r.Kind == lite.RouterApply {
		if login := r.Confirm(); login.Result != lite.LoginOK {
			return lite.ActionAnswer{Login: &login}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), routerAskTime)
	defer cancel()
	got, err := rc.ask(ctx, action, fields)
	clearFields(fields)
	if err != nil {
		return lite.ActionAnswer{Code: lite.ActUnavailable}
	}
	return routerAnswer(got)
}

// enter takes the one place in work and the request's limit.
func (rc *routerCfg) enter(change bool) (lite.ActionAnswer, bool) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if rc.busy {
		return lite.ActionAnswer{Code: lite.ActBusy, Retry: time.Second}, false
	}
	now := rc.clk.Mono().Sub(rc.from)
	limit := &rc.reads
	if change {
		limit = &rc.changes
	}
	if wait := limit.take(now); wait > 0 {
		return lite.ActionAnswer{Code: lite.ActRateLimited, Retry: wait}, false
	}
	rc.busy = true
	return lite.ActionAnswer{}, true
}

func (rc *routerCfg) leave() {
	rc.mu.Lock()
	rc.busy = false
	rc.mu.Unlock()
}

// routerAnswer maps the helper's status: done is the answer's lines as an object (KEY: VALUE;
// the keys of routerLists as lists), a refused field is invalid with its field and reason, busy
// (a change waits for its confirmation, or a confirmation comes too early) is busy.
func routerAnswer(got rcfgspool.Answer) lite.ActionAnswer {
	body := map[string]any{}
	for _, line := range got.Lines {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if k == "lease" || k == "log" { // the keys that come as lists
			list, _ := body[k].([]string)
			body[k] = append(list, v)
			continue
		}
		body[k] = v
	}
	switch got.Code {
	case rcfgspool.CodeDone:
		return lite.ActionAnswer{Body: body}
	case rcfgspool.CodeInvalid:
		field, _ := body["field"].(string)
		reason, _ := body["reason"].(string)
		return lite.ActionAnswer{Code: lite.ActInvalid, Field: field, Reason: reason}
	case rcfgspool.CodeBusy:
		return lite.ActionAnswer{Code: lite.ActAlreadyAsked}
	case rcfgspool.CodeBad:
		return lite.ActionAnswer{Code: lite.ActBadForm}
	}
	return lite.ActionAnswer{Code: lite.ActStoreFailed}
}

// clearFields drops the request's values (a key or password) as far as Go lets it: the strings
// are not written over, but no reference stays.
func clearFields(fields []rcfgspool.Field) {
	for i := range fields {
		fields[i] = rcfgspool.Field{}
	}
}
