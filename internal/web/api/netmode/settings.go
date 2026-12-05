//go:build !router

package netmode

import (
	"context"
	"net/http"

	"nmb/internal/web/server"
)

// The network settings from the page (orchestrator 2026-12-04): the LAN with its DHCP service
// the WAN with PPPoE and the DNS forwarder's upstreams and the Wi-Fi access point, as nmb-netd applies them. netmode.settings shows the values (the PPPoE
// password only as set or not) and the keys root's file locks; netmode.settings_set sends the
// changed keys after the password is checked again; nmb-netd applies them at once and undoes
// them after 300 s unless netmode.settings_confirm keeps them.

// Route ids and addresses of the settings.
const (
	RouteSettings        = "netmode.settings"
	RouteSettingsSet     = "netmode.settings_set"
	RouteSettingsConfirm = "netmode.settings_confirm"
	settingsPath         = "/api/network/settings"
	settingsConfirmPath  = settingsPath + "/confirm"
	settingsAudit        = "web_network_settings_changed"
	maxValue             = 256 // dns_fallback_servers: a list
	maxSettingsBody      = 4096
)

// SettingKeys are the [network] keys the page may set (netdsvc.NetKeys; a test keeps them equal).
var SettingKeys = []string{"gateway_ip", "gateway_netmask", "dhcp_enabled", "dhcp_range_start", "dhcp_range_end", "dhcp_lease_time",
	"wan_proto", "wan_ip", "wan_netmask", "wan_gateway", "wan_mac", "pppoe_user", "pppoe_password", "pppoe_service_name", "pppoe_vlan",
	"dns_mode", "dns_primary", "dns_secondary", "dns_fallback_enabled", "dns_fallback_servers",
	"wifi_country_code", "wifi_enabled", "wifi_ssid", "wifi_psk", "wifi_security", "wifi_band", "wifi_channel", "wifi_channel_width", "wifi_standard",
	"wan_interface", "wan2_interface", "wan_mode", "wan2_gateway", "mode",
	"usb_uplink.enabled", "usb_uplink.interface", "usb_uplink.priority", "wifi_share.enabled", "wifi_share.lan_interface",
	"wifi_share.address",
	"lan_passthrough_enabled", "passthrough_ports", "lag_enabled", "lag_ports", "lag_mode", "lag_hash_policy"}

// NetRequest is one settings verb for nmb-netd: get, set (Values) or confirm.
type NetRequest struct {
	Op       string // get, set, confirm
	ChangeID string
	Values   map[string]string
}

// NetReply is nmb-netd's answer.
type NetReply struct {
	Applied   bool              `json:"applied,omitempty"`
	Code      string            `json:"reason,omitempty"`
	Key       string            `json:"key,omitempty"`
	ChangeID  string            `json:"change_id,omitempty"`
	ConfirmBy int64             `json:"confirm_by_ts,omitempty"`
	Values    map[string]string `json:"values,omitempty"`
	Locked    []string          `json:"locked,omitempty"`
	Pending   string            `json:"pending_change,omitempty"`
	MAC       any               `json:"mac,omitempty"`   // mac: the WAN link's addresses
	Ports     any               `json:"ports,omitempty"` // ports: the wired ports
	Wired     []string          `json:"wired,omitempty"` // wired: the ports given the wired route
	DNS       any               `json:"dns,omitempty"`   // dns_test: each resolver's result
}

func (a *Area) settingsRoutes() []server.Route {
	body := []server.Field{{Name: memberPassword, Kind: server.KindStr, Required: true, Min: 1, Max: maxPassword}}
	for _, k := range SettingKeys {
		body = append(body, server.Field{Name: k, Kind: server.KindStr, Max: maxValue})
	}
	return []server.Route{
		{ID: RouteSettings, Method: http.MethodGet, Pattern: settingsPath, Role: server.RoleOwner, Rate: server.RateRead, Handler: a.serveSettings},
		{ID: RouteSettingsSet, Method: http.MethodPost, Pattern: settingsPath, Role: server.RoleOwner, Rate: server.RateAction,
			MaxBody: maxSettingsBody, Body: body, Handler: a.serveSettingsSet},
		{ID: RouteSettingsConfirm, Method: http.MethodPost, Pattern: settingsConfirmPath, Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{{Name: memberChange, Kind: server.KindStr, Required: true, Min: 1, Max: 64, Check: linkName}}, Handler: a.serveSettingsConfirm},
	}
}

func (a *Area) serveSettings(r *server.Request) server.Answer {
	rep, err := a.d.Net(r.Ctx, NetRequest{Op: "get"})
	if err != nil || rep.Code != "" {
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the network daemon does not answer"}}
	}
	return server.Answer{Body: rep}
}

func (a *Area) serveSettingsSet(r *server.Request) server.Answer {
	vals := map[string]string{}
	for _, k := range SettingKeys {
		if r.Body.Has(k) {
			vals[k] = r.Body.Str(k)
		}
	}
	if len(vals) == 0 {
		return server.Answer{Err: &server.Error{Code: server.CodeMissingField, Detail: "no setting to change"}}
	}
	return a.applyValues(r, vals, RouteSettingsSet)
}

// applyValues checks the password again and sends vals as one timed change (route: the audit's).
func (a *Area) applyValues(r *server.Request, vals map[string]string, route string) server.Answer {
	return a.withPassword(r, func() server.Answer { return a.setValues(r, vals, route) })
}

// setValues sends vals as one timed change; the caller has checked the password.
func (a *Area) setValues(r *server.Request, vals map[string]string, route string) server.Answer {
	id, err := a.d.ID()
	if err != nil {
		return server.Answer{Err: &server.Error{Code: server.CodeInternal, Detail: "no change id"}}
	}
	rep, err := a.d.Net(r.Ctx, NetRequest{Op: "set", ChangeID: id, Values: vals})
	return a.settingsAnswer(rep, err, id, route)
}

// withPassword runs change, one network change at a time, once the password is checked again.
func (a *Area) withPassword(r *server.Request, change func() server.Answer) server.Answer {
	pw := []byte(r.Body.Str(memberPassword))
	defer clear(pw)
	if !a.mu.TryLock() {
		return server.Answer{Err: &server.Error{Code: server.CodeRateLimited, Detail: "another network change runs", RetryAfterS: 1}}
	}
	defer a.mu.Unlock()
	if refusal := loginRefusal(r.Confirm(pw)); refusal != nil {
		return server.Answer{Err: refusal}
	}
	return change()
}

func (a *Area) serveSettingsConfirm(r *server.Request) server.Answer {
	id := r.Body.Str(memberChange)
	rep, err := a.d.Net(r.Ctx, NetRequest{Op: "confirm", ChangeID: id})
	return a.settingsAnswer(rep, err, id, RouteSettingsConfirm)
}

func (a *Area) settingsAnswer(rep NetReply, err error, id, route string) server.Answer {
	switch {
	case err != nil:
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the network daemon does not answer"}}
	case rep.Code == "confirm_pending":
		return server.Answer{Err: &server.Error{Code: "busy", Detail: "another change waits for its confirm", Params: map[string]any{"reason": rep.Code}}}
	case !rep.Applied:
		field := rep.Key
		if field == "" {
			field = "values"
		}
		return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "the network daemon refused",
			Issues: []server.Issue{{Field: codeWord(field), Code: codeWord(rep.Code)}}}}
	}
	if a.d.Audit != nil {
		a.d.Audit(settingsAudit, []string{route, id})
	}
	rep.ChangeID = id
	return server.Answer{Body: rep}
}

// netCall is the settings verbs over Deps.Net (nil: the routes are not registered).
type netCall func(ctx context.Context, r NetRequest) (NetReply, error)
