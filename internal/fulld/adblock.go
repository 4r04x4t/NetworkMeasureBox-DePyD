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
	"nmb/internal/web/server"
)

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
				rep, err := call(ctx, ctlproto.Request{Verb: x.Verb, Seconds: x.Seconds, Preset: x.Preset, Enabled: x.Enabled, Kind: x.Kind, Name: x.Name})
				return rep.OK, rep.Code, err
			},
			Audit: p.Audit,
		})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}
