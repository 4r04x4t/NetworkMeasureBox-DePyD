//go:build !router

package general

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// The loss and latency alerts of the general build's bot (package ALERTS, SETWEB slice 6): the
// probe's newest finished minute as nmbd's status record shows it (probe_minute and one line
// per target, probe_<n> = "<address> sent <n> lost <n> [rtt_us <min>/<avg>/<max>/<p95> ...]")
// against telegram.alert_on_loss, alert_loss_threshold_pct, alert_on_latency and
// alert_latency_threshold_ms. The router's alert engine (internal/bot) is not changed: this
// runs beside it, in the general build only.
//
// Hysteresis: an alert is raised after raiseMinutes minutes in a row over the threshold, and
// cleared (a recovery message) after clearMinutes minutes in a row under clearShare of it. A
// minute with nothing sent says nothing. Rate limit: at most maxPerHour messages per kind in
// any hour; a message that is held back changes no state, so it is sent when it may be.

// Hysteresis and rate limit.
const (
	raiseMinutes = 3
	clearMinutes = 5
	clearShare   = 0.8
	maxPerHour   = 4
	hour         = time.Hour
)

// Bounds of what is read of a record (it comes from another user's process).
const (
	maxTargets    = 32
	maxLineBytes  = 160
	maxMinuteText = len("2006-01-02T15:04:05Z")
	maxCount      = 1 << 40
	maxRTTus      = 60_000_000
)

// Quality is the bot's loss and latency settings.
type Quality struct {
	OnLoss, OnLatency  bool
	OnFlood            bool // telegram.alert_on_flood (SEC-FLOOD)
	OnFailover         bool // the WAN failover (G5b; no setting, on in DefaultQuality as in Python)
	LossPct, LatencyMs float64
}

// Any reports whether either alert is switched on with a usable threshold.
func (q Quality) Any() bool {
	return q.OnLoss && q.LossPct >= 0 || q.OnLatency && q.LatencyMs > 0 || q.OnFlood || q.OnFailover
}

// figures are the figures of one minute over every target.
type figures struct {
	minute     string
	sent, lost int64
	rttSumUs   int64 // sum of the targets' average RTTs
	rttN       int64
}

func (f figures) lossPct() float64 { return float64(f.lost) * 100 / float64(f.sent) }

func (f figures) latencyMs() (float64, bool) {
	if f.rttN == 0 {
		return 0, false
	}
	return float64(f.rttSumUs) / float64(f.rttN) / 1000, true
}

// parseFigures reads the newest minute of the record's details; false when the record has no
// minute or no line of it was readable.
func parseFigures(details []byte) (figures, bool) {
	var members map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(details))
	if err := dec.Decode(&members); err != nil {
		return figures{}, false
	}
	var f figures
	if s, ok := shortText(members["probe_minute"], maxMinuteText); ok && validMinute(s) {
		f.minute = s
	}
	if f.minute == "" {
		return figures{}, false
	}
	for i := 1; i <= maxTargets; i++ {
		line, ok := shortText(members["probe_"+strconv.Itoa(i)], maxLineBytes)
		if !ok {
			continue
		}
		sent, lost, rtt, hasRTT, ok := parseLine(line)
		if !ok {
			continue
		}
		f.sent, f.lost = f.sent+sent, f.lost+lost
		if hasRTT {
			f.rttSumUs, f.rttN = f.rttSumUs+rtt, f.rttN+1
		}
	}
	return f, f.sent > 0
}

// shortText is a JSON string member of at most most bytes.
func shortText(raw json.RawMessage, most int) (string, bool) {
	if len(raw) == 0 || len(raw) > most+2 {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil || len(s) > most {
		return "", false
	}
	return s, true
}

func validMinute(s string) bool {
	_, err := time.Parse(time.RFC3339, s)
	return err == nil
}

// parseLine reads "<address> sent <n> lost <n> [rtt_us <min>/<avg>/<max>/<p95>] ...".
func parseLine(line string) (sent, lost, rttAvg int64, hasRTT, ok bool) {
	f := strings.Fields(line)
	if len(f) < 5 || f[1] != "sent" || f[3] != "lost" {
		return 0, 0, 0, false, false
	}
	sent, e1 := strconv.ParseInt(f[2], 10, 64)
	lost, e2 := strconv.ParseInt(f[4], 10, 64)
	if e1 != nil || e2 != nil || sent <= 0 || sent > maxCount || lost < 0 || lost > sent {
		return 0, 0, 0, false, false
	}
	if len(f) >= 7 && f[5] == "rtt_us" {
		rttAvg, hasRTT = rttMean(f[6])
	}
	return sent, lost, rttAvg, hasRTT, true
}

// rttMean is the avg of "<min>/<avg>/<max>/<p95>" within maxRTTus.
func rttMean(s string) (int64, bool) {
	parts := strings.Split(s, "/")
	if len(parts) != 4 {
		return 0, false
	}
	v, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || v < 0 || v > maxRTTus {
		return 0, false
	}
	return v, true
}

// alarm is one kind's state: raised or not, the run of minutes, and the times of its messages.
type alarm struct {
	raised      bool
	over, under int
	sent        []time.Duration // monotonic times of the messages of the last hour
}

// The changes an alarm reports.
const (
	alarmNone = iota
	alarmRaise
	alarmClear
)

// step takes one minute's value (measured false: nothing to judge) and the time now; it
// returns the change to send. Nothing changes when the rate limit holds the message back.
func (a *alarm) step(value, limit float64, measured bool, now time.Duration) int {
	if !measured {
		return alarmNone
	}
	switch {
	case value > limit:
		a.over, a.under = a.over+1, 0
	case value < limit*clearShare:
		a.over, a.under = 0, a.under+1
	default:
		a.over, a.under = 0, 0
	}
	want := alarmNone
	if !a.raised && a.over >= raiseMinutes {
		want = alarmRaise
	} else if a.raised && a.under >= clearMinutes {
		want = alarmClear
	}
	if want == alarmNone || !a.may(now) {
		return alarmNone
	}
	a.sent = append(a.sent, now)
	a.raised = want == alarmRaise
	return want
}

// may reports whether a message may go now (fewer than maxPerHour in the last hour).
func (a *alarm) may(now time.Duration) bool {
	for len(a.sent) > 0 && now-a.sent[0] >= hour {
		a.sent = a.sent[1:]
	}
	return len(a.sent) < maxPerHour
}

// qualityWatch is the two alarms and the last minute judged.
type qualityWatch struct {
	q             Quality
	last          string
	loss, latency alarm
}

// qualityNote is one message to send: its text key and values.
type qualityNote struct {
	key                 string
	value, limit, label string
	primary, active     string // the WAN failover's links (link names, checked)
}

// observe judges a record's newest minute once; it returns the messages to send.
func (w *qualityWatch) observe(details []byte, now time.Duration) []qualityNote {
	f, ok := parseFigures(details)
	if !ok || f.minute == w.last {
		return nil
	}
	w.last = f.minute
	label := strings.Replace(strings.TrimSuffix(f.minute, "Z"), "T", " ", 1)
	var out []qualityNote
	if w.q.OnLoss {
		v := f.lossPct()
		switch w.loss.step(v, w.q.LossPct, true, now) {
		case alarmRaise:
			out = append(out, qualityNote{key: "loss_high", value: number(v), limit: number(w.q.LossPct), label: label})
		case alarmClear:
			out = append(out, qualityNote{key: "loss_ok", value: number(v), limit: number(w.q.LossPct), label: label})
		}
	}
	if w.q.OnLatency {
		v, has := f.latencyMs()
		switch w.latency.step(v, w.q.LatencyMs, has, now) {
		case alarmRaise:
			out = append(out, qualityNote{key: "latency_high", value: number(v), limit: number(w.q.LatencyMs), label: label})
		case alarmClear:
			out = append(out, qualityNote{key: "latency_ok", value: number(v), limit: number(w.q.LatencyMs), label: label})
		}
	}
	return out
}

// number is a figure with one decimal at most.
func number(v float64) string {
	s := strconv.FormatFloat(v, 'f', 1, 64)
	return strings.TrimSuffix(s, ".0")
}
