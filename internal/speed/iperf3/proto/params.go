package proto

import (
	"encoding/json"
	"fmt"
)

// Params is the client's parameter object (send_parameters; brief M-09 3.2 "Parameters sent").
// Members with a nil pointer or a false flag are left out, as upstream leaves them out. There
// is no "congestion" member: each side keeps its own default (Orchestrator, 2026-11-11, Q1).
type Params struct {
	TCP           bool    `json:"tcp,omitempty"`
	UDP           bool    `json:"udp,omitempty"`
	Omit          int     `json:"omit"`
	Time          int     `json:"time"`
	Num           int     `json:"num"`
	BlockCount    int     `json:"blockcount"`
	Parallel      int     `json:"parallel"`
	Reverse       bool    `json:"reverse,omitempty"`
	Bidirectional bool    `json:"bidirectional,omitempty"`
	Len           int     `json:"len,omitempty"`
	Bandwidth     *uint64 `json:"bandwidth,omitempty"`
	PacingTimer   int     `json:"pacing_timer,omitempty"`
	ClientVersion string  `json:"client_version"`
}

// Limits of the members, from the server's own checks (get_parameters; brief M-09 3.1 point 4).
const (
	maxTime     = 86400
	maxOmit     = 600
	maxParallel = 128
	maxTCPLen   = 1 << 20
	maxVersion  = 64
)

// Validate checks the members against upstream's server checks, so that a server never refuses
// the parameters for their form.
func (p Params) Validate() error {
	switch {
	case p.TCP == p.UDP:
		return fmt.Errorf("iperf3 params: exactly one of tcp and udp")
	case p.Time < 1 || p.Time > maxTime:
		return fmt.Errorf("iperf3 params: time %d out of 1..%d", p.Time, maxTime)
	case p.Omit < 0 || p.Omit > maxOmit:
		return fmt.Errorf("iperf3 params: omit %d out of 0..%d", p.Omit, maxOmit)
	case p.Parallel < 1 || p.Parallel > maxParallel:
		return fmt.Errorf("iperf3 params: parallel %d out of 1..%d", p.Parallel, maxParallel)
	case p.Reverse && p.Bidirectional:
		return fmt.Errorf("iperf3 params: reverse and bidirectional together")
	case p.TCP && (p.Len < 0 || p.Len > maxTCPLen):
		return fmt.Errorf("iperf3 params: len %d out of 0..%d", p.Len, maxTCPLen)
	case p.ClientVersion == "" || len(p.ClientVersion) > maxVersion:
		return fmt.Errorf("iperf3 params: client_version of %d bytes", len(p.ClientVersion))
	}
	return nil
}

// Encode validates and marshals the parameters (at most MaxParamsFrame bytes).
func (p Params) Encode() ([]byte, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	b, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("iperf3 params: %w", err)
	}
	if len(b) > MaxParamsFrame {
		return nil, fmt.Errorf("iperf3 params: %d bytes over %d", len(b), MaxParamsFrame)
	}
	return b, nil
}
