//go:build !router

package iperfsrv

import (
	"encoding/json"

	"nmb/internal/speed/iperf3/proto"
	"nmb/internal/statefile/strictjson"
)

// Error numbers the server sends after SERVER_ERROR (upstream iperf_api.h; the client prints
// its own text for each).
const (
	errDuration   int32 = 5  // IEDURATION
	errNumStreams int32 = 6  // IENUMSTREAMS
	errBlockSize  int32 = 7  // IEBLOCKSIZE
	errOmit       int32 = 12 // IEOMIT
	errUnimp      int32 = 13 // IEUNIMP: UDP, SCTP, bidirectional, byte or block counts, authentication
	errMaxTest          = proto.ErrMaxDuration
	errExpired          = proto.ErrTestDurationExpire
)

// Limits of a test on the box (LAN tests; upstream allows a day).
const (
	MaxSeconds = 120     // time + omit
	MaxStreams = 16      // parallel
	maxLen     = 1 << 20 // upstream's TCP block limit
)

// Plan is what one test runs.
type Plan struct {
	Seconds  int
	Omit     int
	Streams  int
	Reverse  bool
	Version  string // the client's version text (logged as a class, never shown)
	ServerJS bool   // get_server_output (ignored: nothing of the server's output is sent)
}

// wireParams are the members the server reads; a client sends more (window, MSS, nodelay,
// congestion, title, ...), and those are ignored as an upstream server ignores what it cannot
// honour here: this server keeps the kernel's defaults.
type wireParams struct {
	TCP        bool   `json:"tcp"`
	UDP        bool   `json:"udp"`
	SCTP       bool   `json:"sctp"`
	Omit       int    `json:"omit"`
	Time       int    `json:"time"`
	Num        int64  `json:"num"`
	BlockCount int64  `json:"blockcount"`
	Parallel   int    `json:"parallel"`
	Reverse    bool   `json:"reverse"`
	Bidir      bool   `json:"bidirectional"`
	Len        int    `json:"len"`
	AuthToken  string `json:"authtoken"`
	Version    string `json:"client_version"`
	ServerOut  bool   `json:"get_server_output"`
}

// ParsePlan checks the client's parameter object. It answers the plan, or the error number
// the server sends back (0: taken).
func ParsePlan(body []byte) (Plan, int32) {
	var w wireParams
	if strictjson.Check(body, strictjson.DefaultDepth) != nil || json.Unmarshal(body, &w) != nil || !w.supported() {
		return Plan{}, errUnimp
	}
	if n := w.outOfRange(); n != 0 {
		return Plan{}, n
	}
	return Plan{Seconds: w.Time, Omit: w.Omit, Streams: w.Parallel, Reverse: w.Reverse, Version: w.Version, ServerJS: w.ServerOut}, 0
}

// supported: a TCP test in one direction that ends by time, without authentication.
func (w wireParams) supported() bool {
	return w.TCP && !w.UDP && !w.SCTP && !w.Bidir && w.Num == 0 && w.BlockCount == 0 && w.AuthToken == ""
}

// outOfRange is the error number of the first member out of the box's limits (0: none).
func (w wireParams) outOfRange() int32 {
	switch {
	case w.Time < 1:
		return errDuration
	case w.Omit < 0:
		return errOmit
	case w.Time+w.Omit > MaxSeconds:
		return errMaxTest
	case w.Parallel < 1 || w.Parallel > MaxStreams:
		return errNumStreams
	case w.Len < 0 || w.Len > maxLen:
		return errBlockSize
	}
	return 0
}
