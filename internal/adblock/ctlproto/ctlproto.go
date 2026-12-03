//go:build !router

// Package ctlproto is the wire form of nmb-adblock's control socket (brief N-12 4.8): one JSON
// line each way. It has no dependency, so nmbd talks to the blocker without linking its code.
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
	SocketPath  = "/run/nmb-adblock/ctl.sock"
	RequestMax  = 512
	ResponseMax = 64 << 10
)

// Request is one call (unknown fields are refused by the blocker).
type Request struct {
	Verb    string `json:"verb"`
	State   string `json:"state,omitempty"`   // set_state: on, off
	Seconds int    `json:"seconds,omitempty"` // pause: 1..86400
	Preset  string `json:"preset,omitempty"`  // lists.set
	Enabled *bool  `json:"enabled,omitempty"` // lists.set, rules.set
	Kind    string `json:"kind,omitempty"`    // rules.set: allow, deny
	Name    string `json:"name,omitempty"`    // rules.set: a DNS name (it and every name below it)
}

// Reply is the real outcome (KF-0237); Status is the status record for "status".
type Reply struct {
	OK     bool            `json:"ok"`
	Code   string          `json:"code,omitempty"` // invalid, busy
	Status json.RawMessage `json:"status,omitempty"`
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
