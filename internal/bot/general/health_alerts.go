//go:build !router

package general

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"nmb/internal/botstat"
)

// Proactive operational health watches: CPU temperature, low disk space, speed test data cap
// reached/reset, and systemd unit failed/recovered transitions.

const (
	cpuTempHighC     = 80.0
	cpuTempClearC    = 72.0
	diskLowPct       = 10.0
	diskClearPct     = 15.0
	healthRaisePolls = 3
	healthClearPolls = 3
	healthPerHour    = 2
	healthPollEvery  = 3
)

func allowHealthSend(sent *[]time.Duration, now time.Duration) bool {
	kept := (*sent)[:0]
	for _, at := range *sent {
		if now-at < hour {
			kept = append(kept, at)
		}
	}
	*sent = kept
	if len(*sent) >= healthPerHour {
		return false
	}
	*sent = append(*sent, now)
	return true
}

// tempWatch tracks CPU temperature with hysteresis (raise >= 80C x3, clear <= 72C x3).
type tempWatch struct {
	raised      bool
	over, under int
	sent        []time.Duration
}

func (w *tempWatch) observe(h botstat.Health, now time.Duration) []qualityNote {
	if !h.CPUTempKnown {
		return nil
	}
	switch {
	case h.CPUTempC >= cpuTempHighC:
		w.over, w.under = w.over+1, 0
	case h.CPUTempC <= cpuTempClearC:
		w.over, w.under = 0, w.under+1
	default:
		w.over, w.under = 0, 0
	}
	val := number(h.CPUTempC)
	lim := strconv.Itoa(int(cpuTempHighC))
	if !w.raised && w.over >= healthRaisePolls && allowHealthSend(&w.sent, now) {
		w.raised = true
		return []qualityNote{{key: "cpu_temp_high", value: val, limit: lim}}
	}
	if w.raised && w.under >= healthClearPolls && allowHealthSend(&w.sent, now) {
		w.raised = false
		return []qualityNote{{key: "cpu_temp_ok", value: val, limit: lim}}
	}
	return nil
}

// diskWatch tracks state filesystem free space with hysteresis and optional MinFreeMB.
type diskWatch struct {
	raised  bool
	low, ok int
	sent    []time.Duration
}

func (w *diskWatch) isLow(h botstat.Health) bool {
	if h.DiskFreePct <= diskLowPct {
		return true
	}
	return h.MinFreeMB > 0 && h.DiskFreeMB <= h.MinFreeMB
}

func (w *diskWatch) isClear(h botstat.Health) bool {
	if h.DiskFreePct < diskClearPct {
		return false
	}
	return h.MinFreeMB == 0 || h.DiskFreeMB >= (h.MinFreeMB*5)/4
}

func (w *diskWatch) formatNote(key string, h botstat.Health) qualityNote {
	val := fmt.Sprintf("%d MB (%s%%)", h.DiskFreeMB, number(h.DiskFreePct))
	lim := strconv.Itoa(int(diskLowPct)) + "%"
	if h.MinFreeMB > 0 {
		lim = strconv.FormatInt(h.MinFreeMB, 10) + " MB"
	}
	return qualityNote{key: key, value: val, limit: lim}
}

func (w *diskWatch) observe(h botstat.Health, now time.Duration) []qualityNote {
	if !h.DiskKnown {
		return nil
	}
	switch {
	case w.isLow(h):
		w.low, w.ok = w.low+1, 0
	case w.isClear(h):
		w.low, w.ok = 0, w.ok+1
	default:
		w.low, w.ok = 0, 0
	}
	if !w.raised && w.low >= healthRaisePolls && allowHealthSend(&w.sent, now) {
		w.raised = true
		return []qualityNote{w.formatNote("disk_low", h)}
	}
	if w.raised && w.ok >= healthClearPolls && allowHealthSend(&w.sent, now) {
		w.raised = false
		return []qualityNote{w.formatNote("disk_ok", h)}
	}
	return nil
}

// dataCapWatch follows scheduler holds caused by daily/period speed-test data caps.
type dataCapWatch struct {
	capped bool
	sent   []time.Duration
}

func isDataCapReason(s string) bool {
	switch s {
	case "data_budget_reached", "daily_limit_reached", "cap_reached", "data_cap_reached", "daily_limit":
		return true
	}
	return false
}

func (w *dataCapWatch) observe(details []byte, now time.Duration) []qualityNote {
	var m struct {
		SchedLast   string `json:"speed_sched_last"`
		SchedReason string `json:"speed_sched_last_reason"`
		LastStatus  string `json:"speed_last_status"`
		LastReason  string `json:"speed_last_reason"`
	}
	if json.NewDecoder(bytes.NewReader(details)).Decode(&m) != nil {
		return nil
	}
	cappedReason := ""
	switch {
	case isDataCapReason(m.SchedReason):
		cappedReason = m.SchedReason
	case (m.LastStatus == "not_run" || m.LastStatus == "skipped_busy") && isDataCapReason(m.LastReason):
		cappedReason = m.LastReason
	}
	if cappedReason != "" && !w.capped {
		if !allowHealthSend(&w.sent, now) {
			return nil
		}
		w.capped = true
		return []qualityNote{{key: "datacap_reached", value: cappedReason}}
	}
	cleared := m.LastStatus == "ok" || (m.SchedLast != "" && m.SchedLast != "held" && !isDataCapReason(m.LastReason))
	if w.capped && cappedReason == "" && cleared {
		w.capped = false
		return []qualityNote{{key: "datacap_reset"}}
	}
	return nil
}

// serviceWatch tracks failed and recovered systemd units from botstat.Services.
type serviceWatch struct {
	failed map[string]bool
	sent   map[string][]time.Duration
}

func (w *serviceWatch) observe(s botstat.Services, now time.Duration) []qualityNote {
	if !s.Known {
		return nil
	}
	if w.failed == nil {
		w.failed = map[string]bool{}
		w.sent = map[string][]time.Duration{}
	}
	var notes []qualityNote
	for _, u := range s.Units {
		if !u.Loaded || !botstat.UnitAllowed(u.Unit) {
			continue
		}
		notes = append(notes, w.observeUnit(u, now)...)
	}
	return notes
}

func (w *serviceWatch) observeUnit(u botstat.Unit, now time.Duration) []qualityNote {
	if u.Active == "failed" && !w.failed[u.Unit] {
		hist := w.sent[u.Unit]
		if !allowHealthSend(&hist, now) {
			w.sent[u.Unit] = hist
			return nil
		}
		w.sent[u.Unit] = hist
		w.failed[u.Unit] = true
		return []qualityNote{{key: "service_failed", value: u.Unit}}
	}
	if u.Active == "active" && w.failed[u.Unit] {
		w.failed[u.Unit] = false
		return []qualityNote{{key: "service_recovered", value: u.Unit}}
	}
	return nil
}

type healthMonitors struct {
	poll int
	dc   dataCapWatch
	temp tempWatch
	disk diskWatch
	svc  serviceWatch
}

func (m *healthMonitors) observe(ctx context.Context, d Deps, details []byte, haveDetails bool, now time.Duration) []qualityNote {
	var notes []qualityNote
	if haveDetails {
		notes = append(notes, m.dc.observe(details, now)...)
	}
	m.poll++
	if (m.poll-1)%healthPollEvery != 0 {
		return notes
	}
	if d.Health != nil {
		ask, cancel := d.Clock.WithTimeout(ctx, qualityAskLimit)
		h, err := d.Health(ask)
		cancel()
		if err == nil {
			notes = append(notes, m.temp.observe(h, now)...)
			notes = append(notes, m.disk.observe(h, now)...)
		}
	}
	if d.Services != nil {
		ask, cancel := d.Clock.WithTimeout(ctx, qualityAskLimit)
		sv, err := d.Services(ask)
		cancel()
		if err == nil {
			notes = append(notes, m.svc.observe(sv, now)...)
		}
	}
	return notes
}
