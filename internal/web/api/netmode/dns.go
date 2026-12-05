//go:build !router

package netmode

import (
	"net/http"
	"net/netip"
	"strings"

	"nmb/internal/config/schema"
	"nmb/internal/web/server"
)

// The DNS test and fallback (package NETGAPS item 3; Python's /api/network/dns/{test,fallback,
// restore}): netmode.dns_test asks nmb-netd to query each configured and fallback resolver and
// shows the time and answer of each; netmode.dns_fallback makes the first two servers of
// dns_fallback_servers the custom resolvers and netmode.dns_restore puts the line's resolvers
// back (dns_mode auto), each a timed settings change with the password again. In router mode the
// box's DNS forwarder uses the choice; the host's own resolver is never changed.

// Route ids and addresses.
const (
	RouteDNSTest     = "netmode.dns_test"
	RouteDNSFallback = "netmode.dns_fallback"
	RouteDNSRestore  = "netmode.dns_restore"
	dnsPath          = "/api/network/dns/"
	codeNoFallback   = "no_fallback"
)

func (a *Area) dnsRoutes() []server.Route {
	pw := []server.Field{{Name: memberPassword, Kind: server.KindStr, Required: true, Min: 1, Max: maxPassword}}
	return []server.Route{
		{ID: RouteDNSTest, Method: http.MethodPost, Pattern: dnsPath + "test", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: []server.Field{}, Handler: a.serveDNSTest},
		{ID: RouteDNSFallback, Method: http.MethodPost, Pattern: dnsPath + "fallback", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: pw, Handler: a.serveDNSFallback},
		{ID: RouteDNSRestore, Method: http.MethodPost, Pattern: dnsPath + "restore", Role: server.RoleOwner, Rate: server.RateAction, MaxBody: maxBody,
			Body: pw, Handler: a.serveDNSRestore},
	}
}

func (a *Area) serveDNSTest(r *server.Request) server.Answer {
	rep, err := a.d.Net(r.Ctx, NetRequest{Op: "dns_test"})
	switch {
	case err != nil:
		return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the network daemon does not answer"}}
	case rep.Code != "":
		return server.Answer{Err: &server.Error{Code: server.CodeNotConfigured, Detail: "no resolver to test", Params: map[string]any{"reason": codeWord(rep.Code)}}}
	}
	return server.Answer{Body: map[string]any{"dns": rep.DNS}}
}

func (a *Area) serveDNSFallback(r *server.Request) server.Answer {
	return a.withPassword(r, func() server.Answer {
		rep, err := a.d.Net(r.Ctx, NetRequest{Op: "get"})
		if err != nil || rep.Code != "" {
			return server.Answer{Err: &server.Error{Code: server.CodeUnavailable, Detail: "the network daemon does not answer"}}
		}
		fb := fallbackPair(fallbackList(rep.Values))
		if len(fb) == 0 {
			return server.Answer{Err: &server.Error{Code: server.CodeInvalid, Detail: "no fallback DNS server is set",
				Issues: []server.Issue{{Field: "dns_fallback_servers", Code: codeNoFallback}}}}
		}
		vals := map[string]string{"dns_mode": "custom", "dns_primary": fb[0], "dns_secondary": ""}
		if len(fb) > 1 {
			vals["dns_secondary"] = fb[1]
		}
		return a.setValues(r, vals, RouteDNSFallback)
	})
}

// fallbackList is dns_fallback_servers, or the setting's default list when it is not set.
func fallbackList(values map[string]string) string {
	if list, ok := values["dns_fallback_servers"]; ok {
		return list
	}
	if key, found := schema.Load().Lookup("network.dns_fallback_servers"); found {
		list, _ := key.Effective()
		return list
	}
	return ""
}

// fallbackPair is the first two addresses of the comma list.
func fallbackPair(list string) []string {
	var out []string
	for _, s := range strings.Split(list, ",") {
		if ip, err := netip.ParseAddr(strings.TrimSpace(s)); err == nil && ip.Zone() == "" && len(out) < 2 {
			out = append(out, ip.String())
		}
	}
	return out
}

func (a *Area) serveDNSRestore(r *server.Request) server.Answer {
	return a.applyValues(r, map[string]string{"dns_mode": "", "dns_primary": "", "dns_secondary": ""}, RouteDNSRestore)
}
