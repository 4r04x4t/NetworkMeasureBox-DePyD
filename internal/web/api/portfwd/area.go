//go:build !router

// Package portfwd is the web area of port forwarding (package GAPS item 4): the owner reads and
// sets router mode's port forwards. nmb-netd checks and applies the list (firewall.forward.set:
// router mode only, a LAN host, never a port the box uses); this area keeps the page's copy and
// passes netd's refusal on as an issue. There is no UPnP: nothing but this page adds a forward.
package portfwd

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"strconv"
	"strings"

	"nmb/internal/web/server"
)

// Route ids and limits.
const (
	RouteGet  = "portforward.get"
	RouteSave = "portforward.save"
	base      = "/api/portforward"
	auditSave = "web_portforward_saved"
	// MaxRules is netd's MaxForwards.
	MaxRules = 32
	ruleMax  = 40
)

// Rule is one forward: Port of the uplink to To:ToPort.
type Rule struct {
	Proto  string     `json:"proto"`
	Port   uint16     `json:"port"`
	To     netip.Addr `json:"to"`
	ToPort uint16     `json:"to_port"`
}

// Reply is netd's answer: a refusal code with the refused rule's index (-1: none).
type Reply struct {
	Applied bool
	Code    string
	Index   int
	Active  int
}

// State is what netd reports: router mode and the forwards in its table.
type State struct {
	Router bool
	Active int
}

// Deps are the area's parts.
type Deps struct {
	Load  func() ([]Rule, error)
	Save  func([]Rule) error
	Send  func(ctx context.Context, rules []Rule) (Reply, error)
	State func(ctx context.Context) (State, error)
	Audit func(event string, names []string) // nil: none
}

// Area is the port forwarding area.
type Area struct{ d Deps }

// New makes the area.
func New(d Deps) (*Area, error) {
	if d.Load == nil || d.Save == nil || d.Send == nil || d.State == nil {
		return nil, errors.New("portforward area: load, save, send and state are needed")
	}
	return &Area{d: d}, nil
}

// Registrar is where the area puts its routes (*server.Server).
type Registrar interface {
	Register(server.Route) error
}

// Register adds the routes.
func (a *Area) Register(r Registrar) error {
	body := []server.Field{{Name: "rules", Kind: server.KindStrList, Required: true, MaxItems: MaxRules, Max: ruleMax,
		Check: func(s string) bool { _, ok := ParseRule(s); return ok }}}
	for _, rt := range []server.Route{
		{ID: RouteGet, Method: http.MethodGet, Pattern: base, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveGet},
		{ID: RouteSave, Method: http.MethodPost, Pattern: base + "/save", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: 4096, Body: body, Handler: a.serveSave},
	} {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}

// ParseRule reads "tcp 8443 192.168.1.10 443" (the page's form of a rule).
func ParseRule(s string) (Rule, bool) {
	f := strings.Fields(s)
	if len(f) != 4 || (f[0] != "tcp" && f[0] != "udp") {
		return Rule{}, false
	}
	p, e1 := strconv.ParseUint(f[1], 10, 16)
	tp, e2 := strconv.ParseUint(f[3], 10, 16)
	to, e3 := netip.ParseAddr(f[2])
	if e1 != nil || e2 != nil || e3 != nil || p == 0 || tp == 0 || !to.Is4() {
		return Rule{}, false
	}
	return Rule{Proto: f[0], Port: uint16(p), To: to, ToPort: uint16(tp)}, true
}

func (a *Area) answer(ctx context.Context) server.Answer {
	rules, err := a.d.Load()
	if err != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the port forwards cannot be read"}}
	}
	if rules == nil {
		rules = []Rule{}
	}
	out := map[string]any{"rules": rules, "netd": false}
	if st, err := a.d.State(ctx); err == nil {
		out["netd"], out["router"], out["active"] = true, st.Router, st.Active
	}
	return server.Answer{Body: out}
}

func (a *Area) serveGet(r *server.Request) server.Answer { return a.answer(r.Ctx) }

func (a *Area) serveSave(r *server.Request) server.Answer {
	var rules []Rule
	for _, s := range r.Body.List("rules") {
		x, ok := ParseRule(s)
		if !ok {
			return refused("invalid", -1)
		}
		rules = append(rules, x)
	}
	rep, err := a.d.Send(r.Ctx, rules)
	switch {
	case err != nil:
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the network service did not answer"}}
	case rep.Index >= 0 || checkCodes[rep.Code]:
		return refused(rep.Code, rep.Index)
	case !rep.Applied || rep.Code != "":
		// netd took no list, or did not keep it (save_failed, busy, a list not verified): the
		// page's copy and the audit stay as they were.
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the network service did not apply and keep the list"}}
	}
	if a.d.Save(rules) != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the port forwards cannot be written"}}
	}
	if a.d.Audit != nil {
		a.d.Audit(auditSave, []string{RouteSave})
	}
	return a.answer(r.Ctx)
}

// checkCodes are netd's refusals of the list itself (an issue of the page's rows).
var checkCodes = map[string]bool{"invalid": true, "port_in_use": true, "duplicate": true, "not_in_lan": true,
	"too_many": true, "not_router": true, "no_lan": true}

// refused is netd's refusal as an issue of "rules" ("rules[i]" for one rule).
func refused(code string, index int) server.Answer {
	field := "rules"
	if index >= 0 {
		field += "[" + strconv.Itoa(index) + "]"
	}
	return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "the port forwards are not taken",
		Issues: []server.Issue{{Field: field, Code: code}}}}
}
