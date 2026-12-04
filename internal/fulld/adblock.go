//go:build !router

package fulld

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"nmb/internal/adblock/ctlproto"
	"nmb/internal/clock"
	"nmb/internal/routerd"
	"nmb/internal/web/api/adblock"
	"nmb/internal/web/api/backup"
	"nmb/internal/web/server"
)

// adblockSocket is the service's control socket (the "This box" card's state check).
const adblockSocket = ctlproto.SocketPath

const adblockBound = 3 * time.Second

// adblockArea registers adblock.* over nmb-adblock's control socket (brief N-12, slice a). nmbd
// holds no right: the socket admits nmbd by SO_PEERCRED and the blocker decides.
func adblockArea(clk clock.Clock) area {
	call := func(ctx context.Context, r ctlproto.Request) (ctlproto.Reply, error) {
		return ctlproto.Call(ctx, ctlproto.SocketPath, r, clk.Wall().Add(adblockBound))
	}
	return func(srv *server.Server, p routerd.GeneralParts) error {
		a, err := adblock.New(adblock.Deps{
			Status: func(ctx context.Context) (json.RawMessage, error) {
				rep, err := call(ctx, ctlproto.Request{Verb: "status"})
				if err == nil && !rep.OK {
					err = errors.New("adblock: status refused")
				}
				return rep.Status, err
			},
			SetState: func(ctx context.Context, on bool) (bool, string, error) {
				st := "off"
				if on {
					st = "on"
				}
				rep, err := call(ctx, ctlproto.Request{Verb: "set_state", State: st})
				return rep.OK, rep.Code, err
			},
			Do: func(ctx context.Context, x adblock.Action) (bool, string, error) {
				rep, err := call(ctx, ctlproto.Request{Verb: x.Verb, Seconds: x.Seconds, Preset: x.Preset, Enabled: x.Enabled, Kind: x.Kind, Name: x.Name, QPS: x.QPS, Addr: x.Addr})
				return rep.OK, rep.Code, err
			},
			Stats: func(ctx context.Context) (json.RawMessage, error) {
				rep, err := call(ctx, ctlproto.Request{Verb: "stats"})
				if err == nil && !rep.OK {
					err = errors.New("adblock: stats refused")
				}
				return rep.Stats, err
			},
			QueryLog: func(ctx context.Context, f adblock.LogFilter) (json.RawMessage, error) {
				rep, err := call(ctx, ctlproto.Request{Verb: "querylog", Addr: f.Client, Q: f.Name})
				if err == nil && !rep.OK {
					err = errors.New("adblock: querylog refused")
				}
				return rep.QueryLog, err
			},
			Audit: p.Audit,
		})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}

type adblockStatus struct {
	State string `json:"state"`
	Lists []struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
	} `json:"lists"`
	Allow []string `json:"allow"`
	Deny  []string `json:"deny"`
}

func adblockCall(ctx context.Context, clk clock.Clock, r ctlproto.Request) (ctlproto.Reply, error) {
	return ctlproto.Call(ctx, ctlproto.SocketPath, r, clk.Wall().Add(adblockBound))
}

func adblockPart(ctx context.Context, clk clock.Clock) (backup.AdblockPart, error) {
	rep, err := adblockCall(ctx, clk, ctlproto.Request{Verb: "status"})
	var st adblockStatus
	if err == nil && (!rep.OK || json.Unmarshal(rep.Status, &st) != nil) {
		err = errors.New("adblock: no status")
	}
	if err != nil {
		return backup.AdblockPart{}, err
	}
	p := backup.AdblockPart{On: st.State != "off", Lists: []string{}, Allow: st.Allow, Deny: st.Deny}
	for _, l := range st.Lists {
		if l.Enabled {
			p.Lists = append(p.Lists, l.ID)
		}
	}
	if p.Allow == nil {
		p.Allow = []string{}
	}
	if p.Deny == nil {
		p.Deny = []string{}
	}
	return p, nil
}

func adblockDo(ctx context.Context, clk clock.Clock, op backup.Op) (bool, string, error) {
	on := op.On
	r := ctlproto.Request{Verb: op.Verb, State: op.State, Preset: op.Preset, Kind: op.Kind, Name: op.Name}
	if op.Verb != "set_state" {
		r.Enabled = &on
	}
	rep, err := adblockCall(ctx, clk, r)
	return rep.OK, rep.Code, err
}
