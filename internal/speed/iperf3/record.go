package iperf3

import (
	"nmb/internal/speed"
	"nmb/internal/speed/iperf3/client"
)

// record is the engine's own record for raw_json (brief M-09 3.5): what was asked, what ran,
// per try what was measured or where it failed. Unknown values are absent, never 0 (fault N4).
// The cookie is never in it.
type record struct {
	Engine        string      `json:"engine_version"`
	Protocol      string      `json:"protocol"`
	Plan          planRecord  `json:"plan"`
	Refusal       string      `json:"plan_refused,omitempty"`
	Reason        string      `json:"reason,omitempty"`
	DirectionsRun []string    `json:"directions_run"`
	Tries         []tryRecord `json:"tries,omitempty"`
	CPU           *cpuRec     `json:"cpu,omitempty"`
	LinkSpeedBps  *uint64     `json:"link_speed_bps,omitempty"`
	// BudgetAfter: some try crossed the byte budget only after its window (kept; for M-05).
	BudgetAfter bool `json:"budget_exceeded_after_window,omitempty"`
}

type planRecord struct {
	Host      string `json:"host"`
	Port      uint16 `json:"port"`
	RangeLast uint16 `json:"port_range_last,omitempty"`
	Protocol  string `json:"protocol"`
	Streams   int    `json:"streams"`
	Seconds   int64  `json:"seconds"`
	OmitS     int64  `json:"omit"`
	Direction string `json:"direction"`
	Trigger   string `json:"trigger,omitempty"`
}

type tryRecord struct {
	Direction       string   `json:"direction"`
	Port            uint16   `json:"port"`
	Reason          string   `json:"reason,omitempty"`
	Phase           string   `json:"failure_phase,omitempty"`
	ServerError     *int32   `json:"server_error,omitempty"`
	ServerErrno     *int32   `json:"server_errno,omitempty"`
	RateBps         *float64 `json:"rate_bps,omitempty"`
	WindowMs        *int64   `json:"window_ms,omitempty"`
	BytesPerStream  []uint64 `json:"bytes_per_stream,omitempty"`
	ServerBytes     []uint64 `json:"server_bytes_per_stream,omitempty"`
	ServerRetrans   *int     `json:"server_sender_has_retransmits,omitempty"`
	ServerCongest   string   `json:"server_congestion,omitempty"`
	ClientCongest   string   `json:"client_congestion,omitempty"`
	ServerCPUTotal  *float64 `json:"server_cpu_util_total,omitempty"`
	RTTMeanMs       *float64 `json:"rtt_mean_ms,omitempty"`
	MaxCwndBytes    *uint64  `json:"max_cwnd_bytes,omitempty"`
	LocalRetrans    *uint64  `json:"local_retransmits,omitempty"`
	ReceiverTimeSrc string   `json:"receiver_time,omitempty"`
	CheckFailed     string   `json:"check_failed,omitempty"`
	BudgetAfter     bool     `json:"budget_exceeded_after_window,omitempty"`
	// Receive window of a download (spec/vectors/speed/iperf3-recv-window.json).
	RecvBufAsked  *int     `json:"recv_buffer_asked,omitempty"`
	RecvBufKernel []int    `json:"recv_buffer_kernel_per_stream,omitempty"`
	RecvRTTMs     *float64 `json:"recv_rtt_ms,omitempty"`
	RecvMinRTTMs  *float64 `json:"recv_min_rtt_ms,omitempty"`
	RecvCeiling   *int     `json:"recv_buffer_ceiling,omitempty"`
	WindowBound   *float64 `json:"window_bound_bps,omitempty"`
	WindowLimited *bool    `json:"window_limited,omitempty"`
}

type cpuRec struct {
	TimeMs    int64 `json:"process_cpu_ms"`
	ElapsedMs int64 `json:"elapsed_ms"`
	CPUs      int   `json:"cpus"`
	Limited   bool  `json:"cpu_limited"`
}

func newRecord(req speed.Request) *record {
	p := req.Plan
	rec := &record{Engine: EngineVersion, Protocol: Code, DirectionsRun: []string{},
		Plan: planRecord{Host: req.Target.Host, Port: req.Target.Port, RangeLast: req.Target.RangeLast,
			Protocol: string(p.Protocol), Streams: p.Streams, Seconds: int64(p.Duration.Seconds()),
			OmitS: int64(p.Omit.Seconds()), Direction: string(p.Direction), Trigger: string(req.Trigger)}}
	if req.Link.SpeedBps > 0 {
		rec.LinkSpeedBps = ptr(req.Link.SpeedBps)
	}
	return rec
}

// addTry records one try, and its direction in directions_run when it reached the running
// phase (REQ-CL-0139: the directions that really ran).
func (rec *record) addTry(reverse bool, a *attempt) {
	dir := "up"
	if reverse {
		dir = "down"
	}
	t := tryRecord{Direction: dir, Port: a.port, Reason: string(a.reason), Phase: a.phase, CheckFailed: a.check}
	if a.fail != nil && a.fail.Server != nil {
		t.ServerError = ptr(a.fail.Server.Number)
		if a.fail.Server.ErrnoKnown {
			t.ServerErrno = ptr(a.fail.Server.Errno)
		}
	}
	measuredValues(&t, a)
	rec.Tries = append(rec.Tries, t)
	rec.BudgetAfter = rec.BudgetAfter || t.BudgetAfter
	if ranData(a) && !containsString(rec.DirectionsRun, dir) {
		rec.DirectionsRun = append(rec.DirectionsRun, dir)
	}
}

// measuredValues adds what the try measured, each only when known.
func measuredValues(t *tryRecord, a *attempt) {
	m := a.m
	t.BytesPerStream = m.PerStream
	t.BudgetAfter = m.BudgetAfterWindow
	t.ClientCongest = m.Congestion
	if a.rate > 0 {
		t.RateBps = ptr(a.rate)
	}
	if m.Window > 0 {
		t.WindowMs = ptr(m.Window.Milliseconds())
	}
	if len(m.Server.Streams) > 0 {
		for _, s := range m.Server.Streams {
			t.ServerBytes = append(t.ServerBytes, s.Bytes)
		}
		t.ServerRetrans = ptr(m.Server.SenderHasRetransmits)
		t.ServerCongest = m.Server.CongestionUsed
		if m.Server.CPUValid {
			t.ServerCPUTotal = ptr(m.Server.CPUTotal)
		}
		t.ReceiverTimeSrc = receiverTimeSource(m)
	}
	recvValues(t, a)
	if s := m.Local1s; s.Known {
		t.MaxCwndBytes = ptr(s.MaxCwndB)
		t.LocalRetrans = ptr(s.Retransmits)
		if s.RTTCount > 0 {
			t.RTTMeanMs = ptr(float64(s.RTTSum.Microseconds()) / float64(s.RTTCount) / 1000)
		}
	}
}

func receiverTimeSource(m client.Measurement) string {
	if m.Reverse {
		return "client_window"
	}
	for _, s := range m.Server.Streams {
		if !s.HasTimes {
			return "client_window"
		}
	}
	return "server_streams"
}

// ranData: the try got past the stream set-up.
func ranData(a *attempt) bool {
	switch a.phase {
	case client.PhaseRunning, client.PhaseResults, client.PhaseEnd:
		return true
	}
	return a.fail == nil && a.reason != speed.ReasonDataBudget && a.m.Window > 0
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func cpuRecord(c speed.CPU) *cpuRec {
	if !c.Known {
		return nil
	}
	return &cpuRec{TimeMs: c.Time.Milliseconds(), ElapsedMs: c.Elapsed.Milliseconds(), CPUs: c.CPUs, Limited: c.Limited}
}

// recvValues adds a download's receive window: the buffer asked, the kernel's buffers, the
// receiver RTT, the queue-free RTT, the autotuning ceiling, the bound they set and whether the rate reached it (each only when known).
func recvValues(t *tryRecord, a *attempt) {
	w := a.m.Recv
	if !a.m.Reverse {
		return
	}
	if a.asked > 0 {
		t.RecvBufAsked = ptr(a.asked)
	}
	if !w.Known {
		return
	}
	t.RecvBufKernel = w.BufBytes
	if w.RTT > 0 {
		t.RecvRTTMs = ptr(rttMs(w.RTT))
	}
	if w.MinRTT > 0 {
		t.RecvMinRTTMs = ptr(rttMs(w.MinRTT))
	}
	if a.ceiling > 0 {
		t.RecvCeiling = ptr(a.ceiling)
	}
	if b := windowBound(w, a.ceiling); b > 0 {
		t.WindowBound = ptr(b)
	}
	t.WindowLimited = windowLimited(w, a.ceiling, a.rate)
}
