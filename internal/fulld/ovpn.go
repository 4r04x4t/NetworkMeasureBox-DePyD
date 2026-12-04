//go:build !router

package fulld

import (
	"context"
	"time"

	"nmb/internal/clock"
	"nmb/internal/routerd"
	"nmb/internal/web/api/ovpn"
	"nmb/internal/web/server"
	"nmb/internal/wg/ctlproto"
)

// ovpnSocket is nmb-ovpn's control socket (svc.SocketPath; a test keeps them equal).
const ovpnSocket = "/run/nmb-ovpn/ctl.sock"

// ovpnBound covers a change: a start or a settings change restarts openvpn and asks netd.
const ovpnBound = 20 * time.Second

// ovpnArea registers ovpn.* over nmb-ovpn's control socket (brief N-14, part N-14c). nmbd holds
// no right: the socket admits nmbd by SO_PEERCRED and nmb-ovpn decides.
func ovpnArea(clk clock.Clock) area {
	return func(srv *server.Server, p routerd.GeneralParts) error {
		a, err := ovpn.New(ovpn.Deps{
			Call: func(ctx context.Context, r ovpn.Request) (ovpn.Reply, error) {
				rep, err := ctlproto.Call(ctx, ovpnSocket, ctlproto.Request{Verb: r.Verb, Name: r.Name, Endpoint: r.Endpoint,
					Settings: r.Settings}, clk.Wall().Add(ovpnBound))
				return ovpn.Reply{OK: rep.OK, Code: rep.Code, Applied: rep.Applied, Status: rep.Status, Issued: rep.Issued}, err
			},
			Audit: p.Audit,
		})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}
