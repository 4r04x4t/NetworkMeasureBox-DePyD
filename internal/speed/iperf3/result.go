package iperf3

import (
	"encoding/json"
	"fmt"

	"nmb/internal/speed"
)

// result maps the attempts to the row's values (brief M-09 3.3, 3.5): each value only from a
// measured direction, nil otherwise; the reason "" when every asked direction was measured,
// partial when one of two was, else the failed direction's own reason.
func (r *run) result() speed.Result {
	res := speed.Result{Refused: r.refused, Usage: r.used, ServerPort: r.req.Target.Port}
	res.Down, res.Up = outcome(r.down), outcome(r.up)
	if stop := r.stoppedBy(); stop != "" {
		res.Reason = stop // a cancelled or over-budget run keeps no value (brief M-09 3.2 "Cancel")
		return res
	}
	if r.down.measured() {
		res.DownBps = ptr(r.down.rate)
	}
	if r.up.measured() {
		res.UpBps = ptr(r.up.rate)
		r.uploadValues(&res)
	}
	res.Retrans = r.retransmits()
	res.Reason = r.reason()
	streams := r.req.Plan.Streams
	res.Streams = &streams
	if r.remote != nil {
		addr := r.remote.Remote.Addr().Unmap()
		res.ServerIP, res.ServerPort = addr.String(), r.remote.Remote.Port()
		v := 4
		if addr.Is6() {
			v = 6
		}
		res.IPVersion = &v
	}
	return res
}

// uploadValues are the values only the sending side measures (TCP_INFO): the loaded latency
// (the mean of the 1-s smoothed RTTs) and the largest congestion window, never a socket buffer.
func (r *run) uploadValues(res *speed.Result) {
	s := r.up.m.Local1s
	if s.RTTCount > 0 {
		res.UpLoadedMs = ptr(float64(s.RTTSum.Microseconds()) / float64(s.RTTCount) / 1000)
	}
	if s.MaxCwndB > 0 {
		w := fmt.Sprintf("max cwnd %d KB", s.MaxCwndB/1024)
		res.TCPWindow = &w
	}
}

// retransmits is the value this box measured itself when it sent (upload, TCP_INFO); for a
// download alone the server's count when it reports one (sender_has_retransmits = 1); else nil
// (brief M-09 3.3, B3).
func (r *run) retransmits() *int64 {
	if r.up.measured() && r.up.m.Local1s.Known {
		n := int64(r.up.m.Local1s.Retransmits) // #nosec G115 -- a sum of 32-bit kernel counters
		return &n
	}
	if !r.down.measured() || r.down.m.Server.SenderHasRetransmits != 1 {
		return nil
	}
	var n int64
	for _, s := range r.down.m.Server.Streams {
		if s.Retransmits < 0 {
			return nil
		}
		n += s.Retransmits
	}
	return &n
}

func (r *run) reason() speed.Reason {
	asked := []*attempt{r.down, r.up}
	var got, want int
	var first speed.Reason
	for _, a := range asked {
		if a == nil {
			continue
		}
		want++
		if a.measured() {
			got++
		} else if first == "" {
			first = a.reason
		}
	}
	if r.req.Plan.Direction == speed.DirectionBoth && r.up == nil {
		want++ // the upload never ran: the download failed
	}
	switch {
	case got == want:
		return ""
	case got > 0:
		return speed.ReasonPartial
	}
	return first
}

// stoppedBy is the reason of a run stopped from outside while a try ran or waited: cancelled,
// or stopped by its byte budget inside a window. A try that never started because the budget
// was already spent (an upload after a download that crossed it after its window) stops
// nothing: the measured download stays and the row is partial (orchestrator, round 3).
func (r *run) stoppedBy() speed.Reason {
	for _, a := range []*attempt{r.down, r.up} {
		if a == nil || neverStarted(a) {
			continue
		}
		if a.reason == speed.ReasonCancelled || a.reason == speed.ReasonDataBudget {
			return a.reason
		}
	}
	return ""
}

// neverStarted: the try was refused before any connection because the budget was spent.
func neverStarted(a *attempt) bool { return a.reason == speed.ReasonDataBudget && a.fail == nil }

func outcome(a *attempt) *speed.Outcome {
	if a == nil {
		return nil
	}
	return &speed.Outcome{Measured: a.measured(), Reason: a.reason, Phase: a.phase}
}

func ptr[T any](v T) *T { return &v }

// finish puts the record into the result.
func finish(res speed.Result, rec *record) speed.Result {
	rec.Reason = string(res.Reason)
	b, err := json.Marshal(rec)
	if err == nil {
		res.RawJSON = b
	}
	return res
}
