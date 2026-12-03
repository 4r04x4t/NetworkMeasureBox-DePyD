//go:build !router

package fulld

import (
	"context"
	"encoding/json"
	"time"

	"nmb/internal/clock"
	"nmb/internal/routerd"
	"nmb/internal/web/api/wg"
	"nmb/internal/web/server"
	"nmb/internal/wg/ctlproto"
)

// wgBound covers a change: the kernel calls of nmb-wg are bounded at 5 s each.
const wgBound = 15 * time.Second

// wgArea registers wg.* over nmb-wg's control socket (brief N-13, this slice). nmbd holds no
// right: the socket admits nmbd by SO_PEERCRED and nmb-wg decides.
func wgArea(clk clock.Clock) area {
	return func(srv *server.Server, p routerd.GeneralParts) error {
		a, err := wg.New(wg.Deps{
			Call: func(ctx context.Context, verb, name, endpoint, key string) (wg.Reply, error) {
				rep, err := ctlproto.Call(ctx, ctlproto.SocketPath, ctlproto.Request{Verb: verb, Name: name, Endpoint: endpoint, PublicKey: key},
					clk.Wall().Add(wgBound))
				return wg.Reply{OK: rep.OK, Code: rep.Code, Applied: rep.Applied, Status: rep.Status, Issued: rep.Issued}, err
			},
			Audit: p.Audit,
			Save: func(ctx context.Context, change json.RawMessage) (wg.Reply, error) {
				rep, err := ctlproto.Call(ctx, ctlproto.SocketPath, ctlproto.Request{Verb: "settings.set", Settings: change}, clk.Wall().Add(wgBound))
				return wg.Reply{OK: rep.OK, Code: rep.Code, Applied: rep.Applied, Status: rep.Status}, err
			},
		})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}
