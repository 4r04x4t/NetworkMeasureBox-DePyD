//go:build !router

package fulld

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"nmb/internal/clock"
	"nmb/internal/routerd"
	"nmb/internal/web/api/backup"
	"nmb/internal/web/api/wg"
	"nmb/internal/web/server"
	"nmb/internal/wg/ctlproto"
)

// wgSocket is the service's control socket (the "This box" card's state check).
const wgSocket = ctlproto.SocketPath

// wgBound covers a change: the kernel calls of nmb-wg are bounded at 5 s each.
const wgBound = 15 * time.Second

// wgArea registers wg.* over nmb-wg's control socket (brief N-13, this slice). nmbd holds no
// right: the socket admits nmbd by SO_PEERCRED and nmb-wg decides.
func (p Places) wgArea(clk clock.Clock) area {
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		a, err := wg.New(wg.Deps{
			Call: func(ctx context.Context, verb, name, endpoint, key string) (wg.Reply, error) {
				rep, err := ctlproto.Call(ctx, ctlproto.SocketPath, ctlproto.Request{Verb: verb, Name: name, Endpoint: endpoint, PublicKey: key},
					clk.Wall().Add(wgBound))
				return wg.Reply{OK: rep.OK, Code: rep.Code, Applied: rep.Applied, Status: rep.Status, Issued: rep.Issued}, err
			},
			Audit: gp.Audit,
			Save: func(ctx context.Context, change json.RawMessage) (wg.Reply, error) {
				rep, err := ctlproto.Call(ctx, ctlproto.SocketPath, ctlproto.Request{Verb: "settings.set", Settings: change}, clk.Wall().Add(wgBound))
				return wg.Reply{OK: rep.OK, Code: rep.Code, Applied: rep.Applied, Status: rep.Status}, err
			},
			Suggestions: func(ctx context.Context) ([]wg.EndpointSuggestion, error) {
				return p.wgSuggestions(ctx, clk), nil
			},
		})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}

func (p Places) wgSuggestions(ctx context.Context, clk clock.Clock) []wg.EndpointSuggestion {
	var out []wg.EndpointSuggestion
	seen := map[string]bool{}
	add := func(ep, src string) {
		if ep != "" && !seen[ep] {
			seen[ep] = true
			out = append(out, wg.EndpointSuggestion{Endpoint: ep, Source: src})
		}
	}
	if part, err := wgPart(ctx, clk); err == nil {
		add(part.Settings.PublicEndpoint, "configured")
	}
	if s, err := (dyndnsStore{p}).Load(); err == nil && s.Enabled && s.Domain != "" {
		add(s.Domain, "dyndns")
	}
	if addrs, err := kernelAddrs(); err == nil {
		for ip := range addrs {
			if !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !ip.IsMulticast() {
				add(ip.String(), "local_ip")
			}
		}
	}
	return out
}

type wgStatus struct {
	Enabled bool `json:"enabled"`
	backup.WGSettings
	Peers []backup.WGPeer `json:"peers"`
}

func wgPart(ctx context.Context, clk clock.Clock) (backup.WGPart, error) {
	rep, err := ctlproto.Call(ctx, ctlproto.SocketPath, ctlproto.Request{Verb: "status"}, clk.Wall().Add(wgBound))
	var st wgStatus
	if err == nil && (!rep.OK || json.Unmarshal(rep.Status, &st) != nil) {
		err = errors.New("wg: no status")
	}
	if err != nil {
		return backup.WGPart{}, err
	}
	if st.DNS == nil {
		st.DNS = []string{}
	}
	if st.Peers == nil {
		st.Peers = []backup.WGPeer{}
	}
	return backup.WGPart{Enabled: st.Enabled, Settings: st.WGSettings, Peers: st.Peers}, nil
}

func wgDo(ctx context.Context, clk clock.Clock, op backup.Op) (bool, string, error) {
	r := ctlproto.Request{Verb: op.Verb, Name: op.Name, PublicKey: op.PublicKey, Settings: op.Settings}
	rep, err := ctlproto.Call(ctx, ctlproto.SocketPath, r, clk.Wall().Add(wgBound))
	return rep.OK, rep.Code, err
}

func wgVerb(ctx context.Context, clk clock.Clock, verb string) (bool, string, error) {
	rep, err := ctlproto.Call(ctx, ctlproto.SocketPath, ctlproto.Request{Verb: verb}, clk.Wall().Add(wgBound))
	return rep.OK, rep.Code, err
}

// ctlStatus is the "status" answer of nmb-wg or nmb-ovpn (one protocol) at sock, for the bot's
// vpn.status (package BOTP).
func ctlStatus(ctx context.Context, sock string, deadline time.Time) (json.RawMessage, error) {
	rep, err := ctlproto.Call(ctx, sock, ctlproto.Request{Verb: "status"}, deadline)
	if err == nil && !rep.OK {
		err = errors.New("status refused")
	}
	return rep.Status, err
}
