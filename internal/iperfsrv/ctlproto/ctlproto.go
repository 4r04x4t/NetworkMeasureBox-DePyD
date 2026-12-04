//go:build !router

// Package ctlproto is the wire form of nmb-iperf3's control socket (package G3c): one JSON line
// each way. It has no dependency, so nmbd talks to the server without linking its code.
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
	SocketPath  = "/run/nmb-iperf3/ctl.sock"
	RequestMax  = 256
	ResponseMax = 4 << 10
)

// Verbs and states.
const (
	VerbStatus = "status"
	VerbSet    = "set_state"
	StateOn    = "on"
	StateOff   = "off"
)

// Firewall states of the server's port, as netd answered.
const (
	FirewallOpen        = "open"         // TCP 5201 open on the owner's side
	FirewallClosed      = "closed"       // the server is off and netd closed the port
	FirewallNotEnforced = "not_enforced" // netd's firewall is off: nothing of NMB's filters the port
	FirewallUnreachable = "unreachable"  // netd did not answer
	FirewallRefused     = "refused"      // netd refused the verb
)

// Request is one call (unknown fields are refused).
type Request struct {
	Verb  string `json:"verb"`
	State string `json:"state,omitempty"`
}

// Status is the server's state and counts; no peer address is kept or shown.
type Status struct {
	State     string `json:"state"` // on, off
	Listening bool   `json:"listening"`
	Port      uint16 `json:"port"`
	Firewall  string `json:"firewall,omitempty"`
	Tests     uint64 `json:"tests"`
	Failed    uint64 `json:"failed"`
	Busy      uint64 `json:"busy_refused"`
	Refused   uint64 `json:"peers_refused"`
	Running   bool   `json:"running"`
	LastEndTS int64  `json:"last_end_ts,omitempty"`
	LastCode  string `json:"last_code,omitempty"`
}

// Reply is the real outcome; Status comes with every answer that is OK.
type Reply struct {
	OK     bool    `json:"ok"`
	Code   string  `json:"code,omitempty"` // invalid, store_failed, listen_failed
	Status *Status `json:"status,omitempty"`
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
	b, _ := json.Marshal(r) // plain types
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
