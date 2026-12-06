// Package brokerpost is the router's way to send a protocol 1 request to the owner's collector
// (package RTHTTPS-2). nmbd on the router links no TLS and may not start a program, so the
// request goes through the HTTPS broker (internal/fetchspool, /usr/libexec/nmb-fetch). The
// broker cannot set a header without putting it on uclient-fetch's command line, so the token
// travels as the body's first line (wire.AppendBodyToken), inside the broker's 0600 body file.
// The collector host must be in /etc/nmb/fetch-hosts and its certificate must chain to
// /etc/nmb/ca.pem (no fingerprint pin on the router).
package brokerpost

import (
	"context"
	"errors"

	"nmb/internal/collector/wire"
	"nmb/internal/fetchspool"
)

// maxToken is the collector's longest bearer value (collector settings.MaxTokenLen).
const maxToken = 200

// maxAnswer bounds a collector answer (the general client's limit is the same order).
const maxAnswer = 64 << 10

// ErrToken is a token the collector would never accept; nothing is sent.
var ErrToken = errors.New("brokerpost: token refused before sending")

// Path of the two protocol 1 routes.
const (
	PathIngest = "/api/ingest"
	PathPoll   = "/api/poll"
)

// Post sends body to https://host+path with the token in the body and returns the answer.
// Neither the token nor the body is logged here or by the broker.
func Post(ctx context.Context, c fetchspool.Client, host, path, token string, body []byte) ([]byte, error) {
	if !validToken(token) {
		return nil, ErrToken
	}
	return c.Do(ctx, fetchspool.Request{Host: host, Path: path, Body: wire.AppendBodyToken(nil, token, body), Max: maxAnswer})
}

// validToken: 1..maxToken visible ASCII bytes, as the collector's ValidBearer (so no newline
// can end the token line early).
func validToken(t string) bool {
	if t == "" || len(t) > maxToken {
		return false
	}
	for i := 0; i < len(t); i++ {
		if t[i] < 0x21 || t[i] > 0x7e {
			return false
		}
	}
	return true
}
