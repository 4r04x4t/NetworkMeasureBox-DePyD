//go:build !router

// Package ctlproto is the wire form of nmb-wg's control socket: one JSON line each way. It has
// no dependency, so nmbd talks to the WireGuard service without linking its code.
package ctlproto

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"time"
)

// The socket and its bounds.
const (
	SocketPath  = "/run/nmb-wg/ctl.sock"
	RequestMax  = 1024
	ResponseMax = 512 << 10
)

// Request is one call (unknown fields are refused).
type Request struct {
	Verb      string          `json:"verb"`                 // status, start, stop, peer.add, peer.delete, settings.set
	Name      string          `json:"name,omitempty"`       // peer.add, peer.delete
	Endpoint  string          `json:"endpoint,omitempty"`   // peer.add: hostport
	PublicKey string          `json:"public_key,omitempty"` // peer.add: the device's own key
	Settings  json.RawMessage `json:"settings,omitempty"`   // settings.set: port, subnet, subnet_ipv6, dns, public_endpoint
	// log.level (brief C-03c): level, minutes (0 resets), the caller's [logging] debug_ttl_min, actor.
	Level      string `json:"level,omitempty"`
	Minutes    int    `json:"minutes,omitempty"`
	MaxMinutes int    `json:"max_minutes,omitempty"`
	By         string `json:"by,omitempty"`
	// log.tail: the lowest level, a search text, the line count, the cursor of the last read.
	Q     string          `json:"q,omitempty"`
	Limit int             `json:"limit,omitempty"`
	After json.RawMessage `json:"after,omitempty"`
}

// Reply is the real outcome (KF-0237). Issued is the one-time profile of peer.add.
type Reply struct {
	OK      bool            `json:"ok"`
	Code    string          `json:"code,omitempty"`
	Applied *bool           `json:"applied,omitempty"`
	Status  json.RawMessage `json:"status,omitempty"`
	Issued  json.RawMessage `json:"issued,omitempty"`
	Log     json.RawMessage `json:"log,omitempty"`  // log.get, log.level: the level in force
	Tail    json.RawMessage `json:"tail,omitempty"` // log.tail: a page of lines
}

// Decode reads one request strictly: one object, known fields only, nothing after it.
func Decode(line []byte) (Request, bool) {
	d := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(line)))
	d.DisallowUnknownFields()
	var r Request
	if d.Decode(&r) != nil || d.More() {
		return Request{}, false
	}
	return r, true
}

// Call sends r to the socket at path and reads the reply.
func Call(ctx context.Context, path string, r Request, deadline time.Time) (Reply, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return Reply{}, err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(deadline)
	b, _ := json.Marshal(r)
	if _, err := c.Write(append(b, '\n')); err != nil {
		return Reply{}, err
	}
	line, err := bufio.NewReaderSize(c, ResponseMax+1).ReadSlice('\n')
	if err != nil {
		return Reply{}, err
	}
	var rep Reply
	if err := json.Unmarshal(line, &rep); err != nil {
		return Reply{}, err
	}
	return rep, nil
}
