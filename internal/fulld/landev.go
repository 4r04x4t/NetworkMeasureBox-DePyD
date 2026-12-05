//go:build !router

package fulld

import (
	"context"

	"nmb/internal/clock"
	"nmb/internal/netdsvc"
	"nmb/internal/routerd"
	"nmb/internal/web/api/landev"
	"nmb/internal/web/server"
)

// landevArea registers the LAN devices routes over nmb-netd's lan.* verbs (package G2).
func landevArea(dial netdsvc.Dial, clk clock.Clock) area {
	return func(srv *server.Server, _ routerd.GeneralParts) error {
		a, err := landev.New(func(ctx context.Context, op string) (any, error) { return netdsvc.CallLAN(ctx, dial, clk, op) })
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}
