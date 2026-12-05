//go:build !router

package oonisvc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
)

// SocketPath is where nmbd asks (RuntimeDirectory=nmb-ooni).
const SocketPath = "/run/nmb-ooni/ooni.sock"

// ErrNoService means the service does not answer (the component is not installed or stopped).
var ErrNoService = errors.New("oonisvc: the service does not answer")

// Ask sends one request and reads the answer; ctx bounds the whole exchange (the caller's
// timeout).
func Ask(ctx context.Context, socket string, op string) (Response, error) {
	return Send(ctx, socket, Request{Op: op})
}

// Send sends one request (a run's groups and URL) and reads the answer.
func Send(ctx context.Context, socket string, req Request) (Response, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return Response{}, ErrNoService
	}
	defer func() { _ = c.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	b, _ := json.Marshal(req)
	if _, err := c.Write(append(b, '\n')); err != nil {
		return Response{}, ErrNoService
	}
	line, err := bufio.NewReaderSize(c, responseMax+1).ReadSlice('\n')
	if err != nil {
		return Response{}, ErrNoService
	}
	var r Response
	if err := json.Unmarshal(line, &r); err != nil {
		return Response{}, errors.New("oonisvc: answer refused")
	}
	return r, nil
}
