package lite

import (
	"encoding/json"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// The topics of the live stream, made from the daemon's status record (nmb-status/1; the texts
// of its details are those of internal/routerd: measurestatus.go, outagestatus.go, speedrun.go).
// A value the record does not carry, or carries in a form this file does not know, is left out:
// never 0, never a guess. Codes (states, causes) are passed on as codes; the page gives them
// their text.

// Topic names (web/pages.json names the same).
const (
	TopicLine    = "line"
	TopicTargets = "targets"
	TopicOutage  = "outage"
	TopicSpeed   = "speed"
	TopicSys     = "sys"
	TopicMem     = "mem"
)

// Topics are all topics, in the order they are sent.
func Topics() []string {
	return []string{TopicLine, TopicTargets, TopicOutage, TopicSpeed, TopicSys, TopicMem}
}

const (
	maxTargets = 16
	maxCodeLen = 64
	// startRound: the daemon's start time is rounded down to this, so that the one-second
	// steps of uptime_s against as_of_ts do not make a new value at every record.
	startRound = 10_000
)

type record struct {
	State       string `json:"state"`
	AsOfTS      int64  `json:"as_of_ts"`
	Version     string `json:"version"`
	LastRestart struct {
		Reason string `json:"reason"`
	} `json:"last_restart"`
	Errors []struct {
		Code string `json:"code"`
	} `json:"errors"`
	Details details `json:"details"`
}

// details are the record's members by name.
type details map[string]json.RawMessage

func (d details) str(key string) string {
	var s string
	if json.Unmarshal(d[key], &s) != nil {
		return ""
	}
	return s
}

func (d details) num(key string) *int64 {
	var n int64
	if raw, ok := d[key]; !ok || json.Unmarshal(raw, &n) != nil || n < 0 {
		return nil
	}
	return &n
}

func (d details) truth(key string) *bool {
	var b bool
	if raw, ok := d[key]; !ok || json.Unmarshal(raw, &b) != nil {
		return nil
	}
	return &b
}

// code passes a code on when it has a code's form (lower case letters, digits, underscore). It
// is used for every code of every view and kept out of line (the router build's size).
//
//go:noinline
func code(s string) string {
	if s == "" || len(s) > maxCodeLen {
		return ""
	}
	for _, c := range []byte(s) {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return ""
		}
	}
	return s
}

// stampMs reads an RFC 3339 time of the record as wall milliseconds.
func stampMs(s string) *int64 {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil || t.UnixMilli() <= 0 {
		return nil
	}
	ms := t.UnixMilli()
	return &ms
}

func count(s string) (int64, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && n >= 0
}

type lineView struct {
	State     string `json:"state"`
	SinceTS   *int64 `json:"since_ts,omitempty"`
	StartedTS *int64 `json:"started_ts,omitempty"`
}

type targetView struct {
	N        int    `json:"n"`
	Addr     string `json:"addr,omitempty"`
	Sent     *int64 `json:"sent,omitempty"`
	Lost     *int64 `json:"lost,omitempty"`
	RTTAvgUs *int64 `json:"rtt_avg_us,omitempty"`
	RTTMaxUs *int64 `json:"rtt_max_us,omitempty"`
	JitterUs *int64 `json:"jitter_us,omitempty"`
}

type targetsView struct {
	MinuteTS *int64       `json:"minute_ts,omitempty"`
	List     []targetView `json:"list"`
}

type outageNow struct {
	StartTS int64  `json:"start_ts"`
	Cause   string `json:"cause"`
	Lost    int64  `json:"lost"`
}

type outageLast struct {
	StartTS    int64  `json:"start_ts"`
	DurationMs int64  `json:"duration_ms"`
	Cause      string `json:"cause"`
	End        string `json:"end,omitempty"`
}

type outageView struct {
	Current *outageNow  `json:"current,omitempty"`
	Last    *outageLast `json:"last,omitempty"`
	Today   *int64      `json:"today,omitempty"`
}

type speedLast struct {
	TS         *int64 `json:"ts,omitempty"`
	Status     string `json:"status"`
	Reason     string `json:"reason,omitempty"`
	DownBps    *int64 `json:"down_bps,omitempty"`
	UpBps      *int64 `json:"up_bps,omitempty"`
	CPULimited *bool  `json:"cpu_limited,omitempty"`
}

// webJob is the test the page started last (package RT-WEB-2, brief D6): queued, running or done.
type webJob struct {
	ID    int64  `json:"id"`
	State string `json:"state"`
}

type speedView struct {
	_      [0]func()  // not comparable: no equality code is generated for it (the router build's size)
	State  string     `json:"state,omitempty"`
	Last   *speedLast `json:"last,omitempty"`
	NextTS *int64     `json:"next_ts,omitempty"`
	// the running job and how many wait (the runner's), what the page may do (off, test, all)
	// and the page's own job
	JobID   *int64  `json:"job_id,omitempty"`
	Waiting *int64  `json:"waiting,omitempty"`
	Actions string  `json:"actions,omitempty"`
	WebJob  *webJob `json:"web_job,omitempty"`
}

type sysView struct {
	State       string   `json:"state"`
	Errors      []string `json:"errors,omitempty"`
	Version     string   `json:"version,omitempty"`
	Revision    string   `json:"revision,omitempty"`
	ClockSynced *bool    `json:"clock_synced,omitempty"`
	Store       string   `json:"store,omitempty"`
	Restart     string   `json:"restart,omitempty"`
	WGState     string   `json:"wg_state,omitempty"`
	WGPeers     *int64   `json:"wg_peers,omitempty"`
}

type memView struct {
	TS      int64  `json:"ts"`
	UptimeS *int64 `json:"uptime_s,omitempty"`
	RssKB   *int64 `json:"rss_kb,omitempty"`
}

// View is every topic's value as JSON, made from one record.
type View map[string][]byte

// BuildView makes the view of an encoded status record; an error means the record is not one.
func BuildView(raw []byte) (View, error) {
	var r record
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	if r.Details == nil {
		r.Details = details{}
	}
	d := r.Details
	last := parseOutageLast(d.str("outage_last"))
	now := parseOutageNow(d.str("outage_current"))
	parts := map[string]any{
		TopicLine:    lineOf(r, last, now),
		TopicTargets: targetsOf(d),
		TopicOutage:  outageView{Current: now, Last: last, Today: parseToday(d.str("outages_today"))},
		TopicSpeed:   speedOf(d),
		TopicSys:     sysOf(r),
		TopicMem:     memView{TS: r.AsOfTS, UptimeS: d.num("uptime_s"), RssKB: d.num("rss_kb")},
	}
	v := View{}
	for name, part := range parts {
		b, err := json.Marshal(part)
		if err != nil {
			return nil, err
		}
		v[name] = b
	}
	return v, nil
}

// lineOf: the line's state and since when: a line that is down since the open outage's start, a
// line that is up since the last outage's end, and without an outage the daemon's start time
// (only when the clock is synced: a start time from an unset clock would be a wrong fact).
func lineOf(r record, last *outageLast, now *outageNow) lineView {
	d := r.Details
	v := lineView{State: code(d.str("line"))}
	if v.State == "" {
		v.State = "unknown"
	}
	switch {
	case v.State == "down" && now != nil:
		v.SinceTS = &now.StartTS
	case (v.State == "up" || v.State == "losing") && last != nil && now == nil:
		end := last.StartTS + last.DurationMs
		v.SinceTS = &end
	}
	up, synced := d.num("uptime_s"), d.truth("clock_synced")
	if v.SinceTS == nil && up != nil && synced != nil && *synced && r.AsOfTS > *up*1000 {
		start := (r.AsOfTS - *up*1000) / startRound * startRound
		v.StartedTS = &start
	}
	return v
}

func targetsOf(d details) targetsView {
	v := targetsView{MinuteTS: stampMs(d.str("probe_minute")), List: []targetView{}}
	n := d.num("probe_targets")
	if n == nil {
		return v
	}
	for i := 1; i <= int(min(*n, maxTargets)); i++ {
		t := parseProbeLine(d.str("probe_" + strconv.Itoa(i)))
		t.N = i
		v.List = append(v.List, t)
	}
	return v
}

// parseProbeLine reads "<address> sent <n> lost <n> [rtt_us <min>/<avg>/<max>/<p95>]
// [jitter_us <n>] [rfc3550_us <n>]"; a line in another form gives an empty target.
func parseProbeLine(s string) targetView {
	f := strings.Fields(s)
	if len(f) < 5 || len(f)%2 == 0 || f[1] != "sent" || f[3] != "lost" {
		return targetView{}
	}
	addr, err := netip.ParseAddr(f[0])
	sent, okSent := count(f[2])
	lost, okLost := count(f[4])
	if err != nil || !okSent || !okLost || lost > sent {
		return targetView{}
	}
	t := targetView{Addr: addr.String(), Sent: &sent, Lost: &lost}
	for i := 5; i+1 < len(f); i += 2 {
		switch f[i] {
		case "rtt_us":
			t.RTTAvgUs, t.RTTMaxUs = parseRTT(f[i+1])
		case "jitter_us":
			if n, ok := count(f[i+1]); ok {
				t.JitterUs = &n
			}
		}
	}
	return t
}

// parseRTT reads "<min>/<avg>/<max>/<p95>" and gives the average and the maximum.
func parseRTT(s string) (avg, maxUs *int64) {
	p := strings.Split(s, "/")
	if len(p) != 4 {
		return nil, nil
	}
	a, okA := count(p[1])
	m, okM := count(p[2])
	if !okA || !okM {
		return nil, nil
	}
	return &a, &m
}

// parseOutageNow reads "<start> <cause> lost_timeout <n> lost_unsendable <n>".
func parseOutageNow(s string) *outageNow {
	f := strings.Fields(s)
	if len(f) != 6 || f[2] != "lost_timeout" || f[4] != "lost_unsendable" {
		return nil
	}
	start, cause := stampMs(f[0]), code(f[1])
	a, okA := count(f[3])
	b, okB := count(f[5])
	if start == nil || cause == "" || !okA || !okB {
		return nil
	}
	return &outageNow{StartTS: *start, Cause: cause, Lost: a + b}
}

// parseOutageLast reads "<start> <duration> ms <cause> [<end>]".
func parseOutageLast(s string) *outageLast {
	f := strings.Fields(s)
	if (len(f) != 4 && len(f) != 5) || f[2] != "ms" {
		return nil
	}
	start, cause := stampMs(f[0]), code(f[3])
	dur, ok := count(f[1])
	if start == nil || cause == "" || !ok {
		return nil
	}
	v := &outageLast{StartTS: *start, DurationMs: dur, Cause: cause}
	if len(f) == 5 {
		v.End = code(f[4])
	}
	return v
}

// parseToday reads the count of "outages <n> ...".
func parseToday(s string) *int64 {
	f := strings.Fields(s)
	if len(f) < 2 || f[0] != "outages" {
		return nil
	}
	if n, ok := count(f[1]); ok {
		return &n
	}
	return nil
}

func speedOf(d details) speedView {
	v := speedView{State: code(d.str("speed_state")), NextTS: d.num("speed_next_run_ts"), JobID: d.num("speed_job_id"),
		Waiting: d.num("speed_waiting"), Actions: code(d.str("web_actions"))}
	if id, state := d.num("web_job_id"), code(d.str("web_job_state")); id != nil && state != "" {
		v.WebJob = &webJob{ID: *id, State: state}
	}
	if status := code(d.str("speed_last_status")); status != "" {
		v.Last = &speedLast{TS: d.num("speed_last_ts"), Status: status, Reason: code(d.str("speed_last_reason")),
			DownBps: d.num("speed_last_down_bps"), UpBps: d.num("speed_last_up_bps"), CPULimited: d.truth("speed_last_cpu_limited")}
	}
	return v
}

func sysOf(r record) sysView {
	d := r.Details
	v := sysView{State: code(r.State), Version: r.Version, Revision: code(d.str("revision")), ClockSynced: d.truth("clock_synced"),
		Store: code(d.str("probe_store")), Restart: code(r.LastRestart.Reason), WGState: code(d.str("wg_state")), WGPeers: d.num("wg_peers")}
	if v.State == "" {
		v.State = "unknown"
	}
	for _, e := range r.Errors {
		if c := code(e.Code); c != "" && len(v.Errors) < maxTargets {
			v.Errors = append(v.Errors, c)
		}
	}
	return v
}
