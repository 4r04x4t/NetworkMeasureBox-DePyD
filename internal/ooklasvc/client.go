//go:build !router

package ooklasvc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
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

// ServerList asks the service for the program's server list (package AUTO follow-up): the
// parsed list, or the refusal code (rate_limited, busy), or an error when the service cannot be
// reached or its answer is not a list.
func ServerList(dial Dial) func(ctx context.Context) ([]ookla.ServerInfo, string, error) {
	return func(ctx context.Context) ([]ookla.ServerInfo, string, error) {
		r, err := ask(ctx, dial, Request{Op: opServers})
		if err != nil {
			return nil, "", err
		}
		if r.Refused != "" {
			return nil, r.Refused, nil
		}
		if r.Output == nil || r.Output.Exit != 0 {
			return nil, "", errAnswer
		}
		list, err := ookla.ParseServers(r.Output.Stdout)
		return list, "", err
	}
}

// ask sends one request and reads the one answer line; a cancel closes the connection.
func ask(ctx context.Context, dial Dial, req Request) (Response, error) {
	c, err := dial(ctx)
	if err != nil {
		return Response{}, err
	}
	defer func() { _ = c.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	b, _ := json.Marshal(req)
	if _, err := c.Write(append(b, '\n')); err != nil {
		return Response{}, err
	}
	line, err := bufio.NewReaderSize(io.LimitReader(c, responseMax+1), 64<<10).ReadBytes('\n')
	var r Response
	if err != nil || len(line) > responseMax || json.Unmarshal(line, &r) != nil {
		return Response{}, errAnswer
	}
	return r, nil
}

var errAnswer = errors.New("ooklasvc: no server list")

// LogCall sends one log verb (log.get, log.level, log.tail) to the service and gives the State
// (log) or the Page (tail) as the service wrote them; a refusal is an error.
func LogCall(dial Dial) func(ctx context.Context, r Request) (json.RawMessage, json.RawMessage, error) {
	return func(ctx context.Context, r Request) (json.RawMessage, json.RawMessage, error) {
		rep, err := ask(ctx, dial, r)
		if err != nil {
			return nil, nil, err
		}
		if rep.Refused != "" {
			return nil, nil, errors.New("ooklasvc: log verb refused: " + rep.Refused)
		}
		return rep.Log, rep.Tail, nil
	}
}
