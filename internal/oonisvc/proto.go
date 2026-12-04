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

	"nmb/internal/ooni"
)

// The exchange's limits and request kinds.
const (
	requestMax  = 4096 // a run's target URL (ooni.TargetMax) and its groups
	responseMax = 4096
	OpStatus    = "status"  // the program's state
	OpPrepare   = "prepare" // fetch and check the pinned program (after the owner's consent)
	OpRemove    = "remove"  // delete the program (the consent was withdrawn)
	OpRun       = "run"     // run groups of experiments (after the owner's consent, nmbd decides)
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
	Op     string   `json:"op"`
	Groups []string `json:"groups,omitempty"` // run: 1-4 known groups
	URL    string   `json:"url,omitempty"`    // run: the owner's own URL, websites only
	Upload bool     `json:"upload,omitempty"` // run: the owner consented to uploading
}

// Response is the answer: a state or a refusal code.
type Response struct {
	Refused string `json:"refused,omitempty"`
	Program string `json:"program,omitempty"`
	Version string `json:"version,omitempty"`
	Failure string `json:"failure,omitempty"` // the last fetch's failure code
	Running string `json:"running,omitempty"` // the id of the run in progress
	Last    string `json:"last,omitempty"`    // the id of the last run started
	RunID   string `json:"run_id,omitempty"`  // run: the id of the run started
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
		if len(r.Groups) == 0 && r.URL == "" && !r.Upload {
			return r, nil
		}
	case OpRun:
		return checkRun(r)
	}
	return Request{}, errRequest
}

// checkRun: known groups, each once; a URL only for the websites group alone, and only one
// ooni.ValidTarget takes (in its clean form).
func checkRun(r Request) (Request, error) {
	if !ooni.ValidGroups(r.Groups) {
		return Request{}, errRequest
	}
	if r.URL == "" {
		return r, nil
	}
	u, err := ooni.ValidTarget(r.URL)
	if err != nil || u != r.URL || len(r.Groups) != 1 || r.Groups[0] != ooni.GroupWebsites {
		return Request{}, errRequest
	}
	return r, nil
}
