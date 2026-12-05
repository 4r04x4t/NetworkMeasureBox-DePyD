//go:build !router

package netmode

import (
	"net/http"
	"net/netip"

	"nmb/internal/web/server"
)

// The USB uplink from the page (package USBUP; Python's /api/usb-uplink/{status,save,
// disconnect}): usb.status shows nmb-netd's USB view (the phones and 4G sticks found by their
// driver, the one picked, whether router mode uses it as the WAN) with the settings; usb.save
// and usb.disconnect send usb_uplink.* as one timed change after the password is checked again
// (kept with netmode.settings_confirm, else undone after 300 s). The Wi-Fi share (Python's
// /api/wifi-share/{status,save}) goes the same way with wifi_share.*: off by default, router
// mode over the box's Wi-Fi client link while on.

// Route ids and addresses of the USB uplink.
const (
	RouteUSBStatus     = "usb.status"
	RouteUSBSave       = "usb.save"
	RouteUSBDisconnect = "usb.disconnect"
	usbPath            = "/api/usb-uplink/"
	// PartUSB is nmb-netd's status part of the USB uplink.
	PartUSB = "usb_uplink"

	RouteShareStatus = "wifi_share.status"
	RouteShareSave   = "wifi_share.save"
	sharePath        = "/api/wifi-share/"
	// PartShare is nmb-netd's status part of the Wi-Fi share.
	PartShare = "wifi_share"
)

// maxShareAddr bounds wifi_share.address ("255.255.255.255/32").
const maxShareAddr = 18

// shareAddr is the form of wifi_share.address: an IPv4 address with a prefix; nmb-netd checks
// it by the setting's rules (private, prefix at most 29, a host of its subnet).
func shareAddr(s string) bool {
	p, err := netip.ParsePrefix(s)
	return err == nil && p.Addr().Is4()
}

// shareKeys are the web's wifi_share keys by the body's names.
func shareKeys() map[string]string {
	return map[string]string{"enabled": "wifi_share.enabled", "lan_interface": "wifi_share.lan_interface", "address": "wifi_share.address"}
}

// usbKeys are the web's usb_uplink keys by the body's names.
func usbKeys() map[string]string {
	return map[string]string{"enabled": "usb_uplink.enabled", "interface": "usb_uplink.interface", "priority": "usb_uplink.priority"}
}

func (a *Area) usbRoutes() []server.Route {
	pw := server.Field{Name: memberPassword, Kind: server.KindStr, Required: true, Min: 1, Max: maxPassword}
	save := []server.Field{pw,
		{Name: "enabled", Kind: server.KindEnum, Enum: []string{"true", "false"}},
		{Name: "interface", Kind: server.KindStr, Max: 15, Check: func(s string) bool { return s == "" || linkName(s) }},
		{Name: "priority", Kind: server.KindEnum, Enum: []string{"backup", "preferred"}}}
	share := []server.Field{pw,
		{Name: "enabled", Kind: server.KindEnum, Enum: []string{"true", "false"}},
		{Name: "lan_interface", Kind: server.KindStr, Max: 15, Check: func(s string) bool { return s == "" || linkName(s) }},
		{Name: "address", Kind: server.KindStr, Max: maxShareAddr, Check: shareAddr}}
	return []server.Route{
		{ID: RouteShareStatus, Method: http.MethodGet, Pattern: sharePath + "status", Role: server.RoleOwner, Rate: server.RateRead, Handler: a.servePart(PartShare, shareKeys())},
		{ID: RouteShareSave, Method: http.MethodPost, Pattern: sharePath + "save", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: share, Handler: a.serveKeys(shareKeys(), RouteShareSave)},
		{ID: RouteUSBStatus, Method: http.MethodGet, Pattern: usbPath + "status", Role: server.RoleOwner, Rate: server.RateRead, Handler: a.servePart(PartUSB, usbKeys())},
		{ID: RouteUSBSave, Method: http.MethodPost, Pattern: usbPath + "save", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: save, Handler: a.serveKeys(usbKeys(), RouteUSBSave)},
		{ID: RouteUSBDisconnect, Method: http.MethodPost, Pattern: usbPath + "disconnect", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{pw}, Handler: func(r *server.Request) server.Answer {
				return a.applyValues(r, map[string]string{"usb_uplink.enabled": "false"}, RouteUSBDisconnect)
			}},
	}
}

// servePart answers nmb-netd's status part with the settings of keys (body name -> key).
func (a *Area) servePart(part string, keys map[string]string) server.Handler {
	return func(r *server.Request) server.Answer {
		st, err := a.d.Part(r.Ctx, part)
		rep, nerr := a.d.Net(r.Ctx, NetRequest{Op: "get"})
		if err != nil || nerr != nil || rep.Code != "" {
			return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the network daemon does not answer"}}
		}
		vals := map[string]string{}
		for name, key := range keys {
			vals[name] = rep.Values[key]
		}
		return server.Answer{Body: map[string]any{"status": st, "values": vals, "pending_change": rep.Pending}}
	}
}

// serveKeys sends the body's keys present as one timed change.
func (a *Area) serveKeys(keys map[string]string, route string) server.Handler {
	return func(r *server.Request) server.Answer {
		vals := map[string]string{}
		for name, key := range keys {
			if r.Body.Has(name) {
				vals[key] = r.Body.Str(name)
			}
		}
		if len(vals) == 0 {
			return server.Answer{Err: &server.Error{Code: server.CodeMissingField, Detail: "no setting to change"}}
		}
		return a.applyValues(r, vals, route)
	}
}
