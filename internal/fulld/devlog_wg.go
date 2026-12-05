//go:build !router

package fulld

import (
	"context"
	"encoding/json"
	"time"

	"nmb/internal/wg/ctlproto"
)

// wgLogCall sends a log verb to nmb-wg's control socket.
func wgLogCall(deadline func() time.Time) sockCall {
	return func(ctx context.Context, verb, l, q string, m, max, n int) (json.RawMessage, json.RawMessage, error) {
		rep, err := ctlproto.Call(ctx, ctlproto.SocketPath,
			ctlproto.Request{Verb: verb, Level: l, Minutes: m, MaxMinutes: max, By: "owner", Q: q, Limit: n}, deadline())
		if err == nil && !rep.OK {
			err = errRefused()
		}
		return rep.Log, rep.Tail, err
	}
}
