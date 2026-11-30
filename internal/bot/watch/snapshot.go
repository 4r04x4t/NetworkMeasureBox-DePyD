// Package watch turns nmbd's status records into the bot's events (package RT-BOT-1, brief
// 5.4, B-R19): an outage that began, an outage that ended, a speed test result. It is pure: no
// clock, no file, no socket. The record comes from another user's process, which may have been
// taken over (brief section 6): every member is read again here by type, bounded, and a text
// is kept only when it has the form of a code or of a time; nothing else of the record can
// reach a message.
package watch

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// Bounds of what is read of a record.
const (
	maxMemberBytes = 160 // an outage member is about 90 bytes
	maxCodeBytes   = 32
	maxSafeInt     = 1<<53 - 1
	stampLen       = len("2006-01-02T15:04:05Z")
	// maxDurationMs keeps an outage's length inside a time.Duration.
	maxDurationMs = (1<<63 - 1) / int64(time.Millisecond)
)

// The values of the members this package compares (docs/cli/nmbd.md).
const (
	LineDown     = "down"
	speedRunning = "running"
	StatusOK     = "ok"
	StatusError  = "error"
)

// Snapshot is what the bot reads of one status record's details.
type Snapshot struct {
	// Instance tells one run of nmbd from another: its pid and its start count.
	Pid, Starts int64
	// Line is the outage engine's line state (a code; "" when absent or not a code).
	Line string
	// ClockSynced: the record says that the kernel calls the clock synchronised.
	ClockSynced bool
	// SpeedRunning: a speed test is running now.
	SpeedRunning bool
	// Current is the open outage, Last the last ended one; nil when absent or not of their form.
	Current *Outage
	Last    *Outage
	// Speed is the last speed result; nil when absent.
	Speed *SpeedResult
}

// Outage is one outage member, typed.
type Outage struct {
	// Key is the start text as nmbd wrote it (RFC 3339 UTC, to the second).
	Key   string
	Start time.Time
	// Duration and Ended are of an ended outage.
	Duration time.Duration
	Ended    bool
	// Cause is nmbd's cause code; "" when it has not a code's form.
	Cause string
}

// SpeedResult is the last speed result, typed. A member that is absent stays nil or "".
type SpeedResult struct {
	Seq    *int64 // speed_last_seq, when nmbd has it (brief section 9)
	TS     *int64
	Status string
	Reason string
	Down   *int64 // bit/s
	Up     *int64
}

// Parse reads the details of a status record. ok is false when details is no JSON object.
func Parse(details []byte) (Snapshot, bool) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(details, &m); err != nil || m == nil {
		return Snapshot{}, false
	}
	s := Snapshot{Line: code(text(m["line"]))}
	s.Pid, _ = whole(m["pid"])
	s.Starts, _ = whole(m["starts"])
	s.ClockSynced = string(m["clock_synced"]) == "true"
	s.SpeedRunning = text(m["speed_state"]) == speedRunning
	s.Current = parseCurrent(text(m["outage_current"]))
	s.Last = parseLast(text(m["outage_last"]))
	if status := code(text(m["speed_last_status"])); status != "" {
		r := &SpeedResult{Status: status, Reason: code(text(m["speed_last_reason"]))}
		r.Seq, r.TS = optional(m["speed_last_seq"]), optional(m["speed_last_ts"])
		r.Down, r.Up = optional(m["speed_last_down_bps"]), optional(m["speed_last_up_bps"])
		s.Speed = r
	}
	return s, true
}

// text is a JSON string member of at most maxMemberBytes; "" for anything else.
func text(raw json.RawMessage) string {
	var v string
	if len(raw) == 0 || raw[0] != '"' || len(raw) > 6*maxMemberBytes || json.Unmarshal(raw, &v) != nil || len(v) > maxMemberBytes {
		return ""
	}
	return v
}

// whole is a JSON whole number member from 0 to 2^53-1.
func whole(raw json.RawMessage) (int64, bool) {
	n, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || n < 0 || n > maxSafeInt || (len(raw) > 0 && raw[0] == '+') {
		return 0, false
	}
	return n, true
}

func optional(raw json.RawMessage) *int64 {
	if n, ok := whole(raw); ok {
		return &n
	}
	return nil
}

// Code reports whether s has a code's form: a lower-case letter, then lower-case letters,
// digits and "_", at most 32 bytes (brief 5.4).
func Code(s string) bool {
	if len(s) == 0 || len(s) > maxCodeBytes || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		if c := s[i]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// code is s when it has a code's form, else "".
func code(s string) string {
	if Code(s) {
		return s
	}
	return ""
}

// stamp reads a start text: exactly RFC 3339 UTC to the second, as nmbd writes it.
func stamp(s string) (time.Time, bool) {
	if len(s) != stampLen {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil || t.UTC().Format(time.RFC3339) != s {
		return time.Time{}, false
	}
	return t.UTC(), true
}

// parseCurrent reads "<start> <cause> lost_timeout <n> lost_unsendable <n>".
func parseCurrent(s string) *Outage {
	f := strings.Split(s, " ")
	if len(f) < 2 {
		return nil
	}
	start, ok := stamp(f[0])
	if !ok {
		return nil
	}
	return &Outage{Key: f[0], Start: start, Cause: code(f[1])}
}

// parseLast reads "<start> <milliseconds> ms <cause>[ <how it ended>]".
func parseLast(s string) *Outage {
	f := strings.Split(s, " ")
	if len(f) < 4 || len(f) > 5 || f[2] != "ms" {
		return nil
	}
	start, ok := stamp(f[0])
	ms, err := strconv.ParseInt(f[1], 10, 64)
	if !ok || err != nil || ms < 0 || ms > maxDurationMs || f[1][0] == '+' {
		return nil
	}
	return &Outage{Key: f[0], Start: start, Duration: time.Duration(ms) * time.Millisecond, Ended: true, Cause: code(f[3])}
}
