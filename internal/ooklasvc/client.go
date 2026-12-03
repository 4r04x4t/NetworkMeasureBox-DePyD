//go:build !router

package ooklasvc

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"

	"nmb/internal/speed/ookla"
)

// Dial opens the service's socket (nmbd's side: statefile or net, bound by the caller).
type Dial func(ctx context.Context) (net.Conn, error)

// Client is ookla.Exec over the service's socket. Any failure is a run that did not start
// (engine_error); a cancel closes the connection, which kills the run in the service.
func Client(dial Dial) ookla.Exec {
	return func(ctx context.Context, iface string, serverID uint32) ookla.Output {
		failed := ookla.Output{Exit: -1, StartFailed: true}
		c, err := dial(ctx)
		if err != nil {
			return failed
		}
		defer func() { _ = c.Close() }()
		stop := context.AfterFunc(ctx, func() { _ = c.Close() })
		defer stop()
		req, _ := json.Marshal(Request{Op: opRun, Iface: iface, ServerID: serverID})
		if _, err := c.Write(append(req, '\n')); err != nil {
			return cancelled(ctx, failed)
		}
		line, err := bufio.NewReaderSize(io.LimitReader(c, responseMax+1), 64<<10).ReadBytes('\n')
		var r Response
		if err != nil || len(line) > responseMax || json.Unmarshal(line, &r) != nil || r.Output == nil {
			return cancelled(ctx, failed)
		}
		return *r.Output
	}
}

func cancelled(ctx context.Context, o ookla.Output) ookla.Output {
	if ctx.Err() != nil {
		return ookla.Output{Exit: -1, Cancelled: true}
	}
	return o
}
