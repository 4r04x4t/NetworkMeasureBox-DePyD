package proto

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
)

// Results is one side's result object (send_results, get_results; brief M-09 3.1 point 8).
type Results struct {
	CPUTotal             float64
	CPUUser              float64
	CPUSystem            float64
	CPUValid             bool // all three are percentages (finite, 0..100); decoded results only
	SenderHasRetransmits int  // 1 yes, 0 no, -1 this side only received
	CongestionUsed       string
	Streams              []StreamResult
}

// StreamResult is one stream of a result object. Bytes are the sender's sent bytes after the
// omit period, or the receiver's received bytes; Retransmits is -1 when not known; the times are
// seconds from the stream's start.
type StreamResult struct {
	ID            int
	Bytes         uint64
	Retransmits   int64
	Jitter        float64
	Errors        int64
	OmittedErrors int64
	Packets       int64
	OmittedPkts   int64
	StartTime     float64
	EndTime       float64
	HasTimes      bool
}

// Limits of a decoded result object (brief M-09 9: numbers range-checked).
const (
	maxBytes       = 1 << 53 // exact in a float64
	maxSeconds     = 86400 + 600 + 60
	maxCongestName = 16 // TCP_CA_NAME_MAX
	maxPercent     = 100
)

// wire forms: a pointer per member, so that a missing member is seen.
type wireResults struct {
	CPUTotal       *float64      `json:"cpu_util_total"`
	CPUUser        *float64      `json:"cpu_util_user"`
	CPUSystem      *float64      `json:"cpu_util_system"`
	SenderRetrans  *float64      `json:"sender_has_retransmits"`
	CongestionUsed *string       `json:"congestion_used,omitempty"`
	Streams        *[]wireStream `json:"streams"`
}

type wireStream struct {
	ID            *float64 `json:"id"`
	Bytes         *float64 `json:"bytes"`
	Retransmits   *float64 `json:"retransmits"`
	Jitter        *float64 `json:"jitter"`
	Errors        *float64 `json:"errors"`
	OmittedErrors *float64 `json:"omitted_errors,omitempty"`
	Packets       *float64 `json:"packets"`
	OmittedPkts   *float64 `json:"omitted_packets,omitempty"`
	StartTime     *float64 `json:"start_time,omitempty"`
	EndTime       *float64 `json:"end_time,omitempty"`
}

// DecodeResults parses the peer's result object and checks it: an object with every member
// upstream requires, numbers in range, and exactly the streams of wantIDs (each once, any
// order). Anything else is ErrProtocol.
func DecodeResults(body []byte, wantIDs []int) (Results, error) {
	var w wireResults
	if err := decodeObject(body, &w); err != nil {
		return Results{}, err
	}
	if w.CPUTotal == nil || w.CPUUser == nil || w.CPUSystem == nil || w.SenderRetrans == nil || w.Streams == nil {
		return Results{}, fmt.Errorf("%w: results lack a required member", ErrProtocol)
	}
	r := Results{CPUTotal: *w.CPUTotal, CPUUser: *w.CPUUser, CPUSystem: *w.CPUSystem}
	r.CPUValid = finiteIn(r.CPUTotal, 0, maxPercent) && finiteIn(r.CPUUser, 0, maxPercent) && finiteIn(r.CPUSystem, 0, maxPercent)
	shr, err := integer(*w.SenderRetrans, -1, 1)
	if err != nil {
		return Results{}, err
	}
	r.SenderHasRetransmits = int(shr)
	if w.CongestionUsed != nil {
		if len(*w.CongestionUsed) > maxCongestName || !printable(*w.CongestionUsed) {
			return Results{}, fmt.Errorf("%w: congestion_used not a short name", ErrProtocol)
		}
		r.CongestionUsed = *w.CongestionUsed
	}
	if r.Streams, err = decodeStreams(*w.Streams, wantIDs); err != nil {
		return Results{}, err
	}
	return r, nil
}

// decodeObject parses exactly one JSON object.
func decodeObject(body []byte, v any) error {
	t := bytes.TrimLeft(body, " \t\r\n")
	if len(t) == 0 || t[0] != '{' {
		return fmt.Errorf("%w: not a JSON object", ErrProtocol)
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%w: %v", ErrProtocol, err)
	}
	if dec.More() {
		return fmt.Errorf("%w: data after the object", ErrProtocol)
	}
	return nil
}

func decodeStreams(ws []wireStream, wantIDs []int) ([]StreamResult, error) {
	if len(ws) != len(wantIDs) {
		return nil, fmt.Errorf("%w: %d streams in the results, %d expected", ErrProtocol, len(ws), len(wantIDs))
	}
	seen := make(map[int]bool, len(ws))
	out := make([]StreamResult, 0, len(ws))
	for _, s := range ws {
		sr, err := decodeStream(s)
		if err != nil {
			return nil, err
		}
		if seen[sr.ID] || !containsInt(wantIDs, sr.ID) {
			return nil, fmt.Errorf("%w: stream id %d unknown or repeated", ErrProtocol, sr.ID)
		}
		seen[sr.ID] = true
		out = append(out, sr)
	}
	return out, nil
}

func decodeStream(s wireStream) (StreamResult, error) {
	if s.ID == nil || s.Bytes == nil || s.Retransmits == nil || s.Jitter == nil || s.Errors == nil || s.Packets == nil {
		return StreamResult{}, fmt.Errorf("%w: stream lacks a required member", ErrProtocol)
	}
	if (s.OmittedErrors == nil) != (s.OmittedPkts == nil) || (s.StartTime == nil) != (s.EndTime == nil) {
		return StreamResult{}, fmt.Errorf("%w: stream has half of a member pair", ErrProtocol)
	}
	var sr StreamResult
	var errs [7]error
	var id, b int64
	id, errs[0] = integer(*s.ID, 1, maxParallel*2+1)
	b, errs[1] = integer(*s.Bytes, 0, maxBytes)
	sr.Retransmits, errs[2] = integer(*s.Retransmits, -1, math.MaxInt32)
	sr.Errors, errs[3] = integer(*s.Errors, -1, maxBytes)
	sr.Packets, errs[4] = integer(*s.Packets, 0, maxBytes)
	sr.OmittedErrors, errs[5] = optInteger(s.OmittedErrors, -1)
	sr.OmittedPkts, errs[6] = optInteger(s.OmittedPkts, 0)
	for _, e := range errs {
		if e != nil {
			return StreamResult{}, e
		}
	}
	sr.ID, sr.Bytes = int(id), uint64(b) // #nosec G115 -- both checked to their ranges above
	if !finiteIn(*s.Jitter, 0, maxSeconds) {
		return StreamResult{}, fmt.Errorf("%w: jitter %v", ErrProtocol, *s.Jitter)
	}
	sr.Jitter = *s.Jitter
	if s.StartTime != nil {
		if !finiteIn(*s.StartTime, 0, maxSeconds) || !finiteIn(*s.EndTime, *s.StartTime, maxSeconds) {
			return StreamResult{}, fmt.Errorf("%w: stream times %v..%v", ErrProtocol, *s.StartTime, *s.EndTime)
		}
		sr.StartTime, sr.EndTime, sr.HasTimes = *s.StartTime, *s.EndTime, true
	}
	return sr, nil
}

func optInteger(v *float64, lo int64) (int64, error) {
	if v == nil {
		return 0, nil
	}
	return integer(*v, lo, maxBytes)
}

// integer checks that a JSON number is a whole number in lo..hi.
func integer(v float64, lo, hi int64) (int64, error) {
	if !finiteIn(v, float64(lo), float64(hi)) || v != math.Trunc(v) {
		return 0, fmt.Errorf("%w: number %v not a whole number in %d..%d", ErrProtocol, v, lo, hi)
	}
	return int64(v), nil
}

func finiteIn(v, lo, hi float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= lo && v <= hi
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func printable(s string) bool {
	for _, c := range []byte(s) {
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

// EncodeResults marshals this side's result object in upstream's member names.
func EncodeResults(r Results) ([]byte, error) {
	streams := make([]map[string]any, 0, len(r.Streams))
	for _, s := range r.Streams {
		m := map[string]any{"id": s.ID, "bytes": s.Bytes, "retransmits": s.Retransmits, "jitter": s.Jitter,
			"errors": s.Errors, "omitted_errors": s.OmittedErrors, "packets": s.Packets,
			"omitted_packets": s.OmittedPkts, "start_time": s.StartTime, "end_time": s.EndTime}
		streams = append(streams, m)
	}
	obj := map[string]any{"cpu_util_total": r.CPUTotal, "cpu_util_user": r.CPUUser,
		"cpu_util_system": r.CPUSystem, "sender_has_retransmits": r.SenderHasRetransmits, "streams": streams}
	if r.CongestionUsed != "" {
		obj["congestion_used"] = r.CongestionUsed
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return nil, fmt.Errorf("iperf3 results: %w", err)
	}
	return b, nil
}

// StreamIDs are the ids upstream gives n streams in the order they connect: 1, then 3, 4, ...
// (iperf_add_stream skips 2, kept upstream for compatibility between versions).
func StreamIDs(n int) []int {
	ids := make([]int, 0, n)
	for i := range n {
		if i == 0 {
			ids = append(ids, 1)
			continue
		}
		ids = append(ids, i+2)
	}
	return ids
}
