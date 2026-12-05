//go:build !router

// Package ooklasvc is nmb-ookla.service (package M-10; orchestrator's decision of 2026-12-03,
// option (a)): the one place that starts Ookla's program. nmbd's own seccomp filter allows no
// fork or exec, so the daemon's Ookla engine asks this service over a unix socket. The service
// runs as its own user, which owns the program's home; it accepts exactly one request kind,
// "run", with a validated interface name and server id, from one peer uid only (checked with
// SO_PEERCRED), checks the pinned program's hash before every start, runs it once and answers
// with the bounded output. Anything else is refused and the connection closed.
package ooklasvc

import (
	"bytes"
	"encoding/json"
	"errors"

	"nmb/internal/obs/logsock"
	"nmb/internal/obs/svclog"
	"nmb/internal/speed/ookla"
)

// Limits of the exchange.
const (
	requestMax  = 512     // one request line
	responseMax = 1 << 20 // the answer: bounded stdout (256 KiB) and stderr (64 KiB), base64
	opRun       = "run"
	opServers   = "servers" // the program's server list (package AUTO follow-up): no test
	maxServerID = 1<<31 - 1
)

// Request is the one request kind.
type Request struct {
	Op       string `json:"op"`
	Iface    string `json:"iface"`
	ServerID uint32 `json:"server_id"`
	// The log verbs' members (op log.get, log.level, log.tail; package SMALLGAPS a): empty for
	// run and servers.
	Level      string `json:"level,omitempty"`
	Minutes    int    `json:"minutes,omitempty"`
	MaxMinutes int    `json:"max_minutes,omitempty"`
	By         string `json:"by,omitempty"`
	Q          string `json:"q,omitempty"`
	Limit      int    `json:"limit,omitempty"`
}

// logOnly is the log verbs' part of a request.
func (r Request) logOnly() logsock.Request {
	return logsock.Request{Verb: r.Op, Level: r.Level, Minutes: r.Minutes, MaxMinutes: r.MaxMinutes, By: r.By, Q: r.Q, Limit: r.Limit}
}

func (r Request) hasLog() bool { return r.logOnly() != logsock.Request{Verb: r.Op} }

// Response is the answer: the run's output, or a refusal code.
type Response struct {
	Refused string        `json:"refused,omitempty"`
	Output  *ookla.Output `json:"output,omitempty"`
	// Log and Tail answer the log verbs (svclog.State, obs/log.Page).
	Log  json.RawMessage `json:"log,omitempty"`
	Tail json.RawMessage `json:"tail,omitempty"`
}

var errRequest = errors.New("ooklasvc: request refused")

// ParseRequest reads one request strictly: known members only, op "run" with a valid interface
// name (or none) and a server id 0..2^31-1, or op "servers" with neither; nothing after the
// object; or a log verb (log.get, log.level, log.tail) with logsock's limits and no interface
// or server id.
func ParseRequest(b []byte) (Request, error) {
	if len(b) == 0 || len(b) > requestMax {
		return Request{}, errRequest
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var r Request
	if err := dec.Decode(&r); err != nil || dec.More() {
		return Request{}, errRequest
	}
	if !r.valid() {
		return Request{}, errRequest
	}
	return r, nil
}

// valid holds a decoded request to its op's form.
func (r Request) valid() bool {
	switch {
	case svclog.IsVerb(r.Op):
		if r.Iface != "" || r.ServerID != 0 {
			return false
		}
		line, _ := json.Marshal(r.logOnly())
		_, err := logsock.ParseRequest(line)
		return err == nil
	case r.hasLog():
		return false
	case r.Op == opServers && r.Iface == "" && r.ServerID == 0:
		return true
	}
	return r.Op == opRun && (r.Iface == "" || ookla.ValidIface(r.Iface)) && r.ServerID <= maxServerID
}
