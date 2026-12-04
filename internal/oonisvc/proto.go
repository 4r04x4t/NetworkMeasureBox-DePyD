//go:build !router

// Package oonisvc is nmb-ooni.service (package M-13): the one place that holds and starts
// OONI's pinned miniooni. nmbd has no fork or exec (its seccomp filter) and owns the policy
// (the owner's consent, the schedule); it asks this service over a unix socket. The service
// runs as its own user without any capability, serves one peer uid only (SO_PEERCRED: nmbd),
// takes a fixed set of request kinds and fetches the program only when nmbd asks after the
// owner's consent.
package oonisvc

import (
	"bytes"
	"encoding/json"
	"errors"
)

// The exchange's limits and request kinds.
const (
	requestMax  = 256
	responseMax = 4096
	OpStatus    = "status"  // the program's state
	OpPrepare   = "prepare" // fetch and check the pinned program (after the owner's consent)
	OpRemove    = "remove"  // delete the program (the consent was withdrawn)
)

// The program's states (data, never text).
const (
	ProgramAbsent   = "absent"
	ProgramFetching = "fetching"
	ProgramReady    = "ready"
	ProgramBad      = "bad"
)

// Request is one request line.
type Request struct {
	Op string `json:"op"`
}

// Response is the answer: a state or a refusal code.
type Response struct {
	Refused string `json:"refused,omitempty"`
	Program string `json:"program,omitempty"`
	Version string `json:"version,omitempty"`
	Failure string `json:"failure,omitempty"` // the last fetch's failure code
}

var errRequest = errors.New("oonisvc: request refused")

// ParseRequest reads one request strictly: known members only, a known op, nothing after it.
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
	switch r.Op {
	case OpStatus, OpPrepare, OpRemove:
		return r, nil
	}
	return Request{}, errRequest
}
