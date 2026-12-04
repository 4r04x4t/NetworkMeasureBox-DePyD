//go:build !router

// Package sysact is the owner's system actions of the general build (package G1): a reboot, a
// restart of NMB's own services, a read-only task list, a least-privilege journal view and a
// read-only check for OS package updates. nmbd (no right, ProtectProc=invisible) writes one small
// request file; the root helper nmb-sysact-apply reads it as untrusted input, does only what the
// closed allow lists below name and publishes the result in its own folder for nmbd to read.
package sysact

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
)

// Actions. Every other word is refused.
const (
	ActReboot  = "reboot"
	ActRestart = "restart"
	ActTasks   = "tasks"
	ActJournal = "journal"
	ActUpdates = "updates"
	// ActOoklaInstall runs the fixed install unit (nmbd --ookla-install as root, package TERMS)
	// and then enables and starts nmb-ookla.service; ActOoklaWithdraw stops and disables the
	// service and runs the fixed withdraw unit. Neither takes an argument.
	ActOoklaInstall  = "ookla_install"
	ActOoklaWithdraw = "ookla_withdraw"
)

// The fixed units of the Ookla actions: the only units those actions start, stop or enable.
const (
	OoklaService      = "nmb-ookla.service"
	OoklaInstallUnit  = "nmb-ookla-install.service"
	OoklaWithdrawUnit = "nmb-ookla-withdraw.service"
)

// Bounds of a request and of what the helper publishes.
const (
	WantMax      = 256
	LinesMin     = 10
	LinesMax     = 300
	LinesDefault = 100
	// MaxAgeS: a request older than this is stale (a reboot request never fires after the boot).
	MaxAgeS  = 120
	TasksMax = 400
	MsgMax   = 400
	// UnitAll restarts every NMB service that is installed; JournalSystem is the whole journal of
	// this boot at priority warning and above.
	UnitAll       = "all"
	JournalSystem = "system"
)

// Units is the allow list of NMB's own services: the only units the helper restarts and the
// only units whose journal it reads one by one. nmb-sysact itself is not on it.
var Units = []string{"nmbd.service", "nmb-netd.service", "nmb-bot.service", "nmb-adblock.service", "nmb-ookla.service", "nmb-wg.service"}

// Want is the request nmbd writes.
type Want struct {
	Action string `json:"action"`
	Unit   string `json:"unit,omitempty"`  // restart: a unit of Units or UnitAll; journal: a unit of Units or JournalSystem
	Lines  int    `json:"lines,omitempty"` // journal only
	ID     string `json:"id"`
	At     int64  `json:"at"` // Unix seconds when nmbd wrote it
}

// ErrWant is any request that is not exactly the closed form.
var ErrWant = errors.New("sysact: request refused")

// ParseWant reads the request strictly: at most WantMax bytes, one object, known members only,
// a 16-hex id, a known action and only the members that action takes.
func ParseWant(b []byte) (Want, error) {
	if len(b) > WantMax {
		return Want{}, ErrWant
	}
	d := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(b)))
	d.DisallowUnknownFields()
	var w Want
	if d.Decode(&w) != nil || d.More() || !IDOK(w.ID) || w.At <= 0 {
		return Want{}, ErrWant
	}
	if !w.argsOK() {
		return Want{}, ErrWant
	}
	if w.Action == ActJournal && w.Lines == 0 {
		w.Lines = LinesDefault
	}
	return w, nil
}

func (w Want) argsOK() bool {
	switch w.Action {
	case ActReboot, ActTasks, ActUpdates, ActOoklaInstall, ActOoklaWithdraw:
		return w.Unit == "" && w.Lines == 0
	case ActRestart:
		return w.Lines == 0 && RestartUnitOK(w.Unit)
	case ActJournal:
		return JournalUnitOK(w.Unit) && (w.Lines == 0 || w.Lines >= LinesMin && w.Lines <= LinesMax)
	}
	return false
}

// RestartUnitOK reports a unit the helper may restart.
func RestartUnitOK(u string) bool { return u == UnitAll || slices.Contains(Units, u) }

// JournalUnitOK reports a journal the helper may read.
func JournalUnitOK(u string) bool { return u == JournalSystem || slices.Contains(Units, u) }

// IDOK reports 16 lower-case hex digits.
func IDOK(id string) bool {
	if len(id) != 16 {
		return false
	}
	for i := range len(id) {
		if c := id[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Task is one process of the read-only list: no command line (it may hold a secret), no action.
type Task struct {
	PID   int    `json:"pid"`
	Name  string `json:"name"`
	User  string `json:"user,omitempty"` // absent when the uid has no name
	UID   int    `json:"uid"`
	State string `json:"state"`
	RSSKB int64  `json:"rss_kb"`
	CPUS  int64  `json:"cpu_s"` // user + system time since the start, whole seconds
}

// Line is one journal entry.
type Line struct {
	TimeUS   int64  `json:"time_us"`
	Unit     string `json:"unit,omitempty"`
	Priority int    `json:"priority"`
	Message  string `json:"message"`
}

// Updates is the read-only package check. Manager is "apt", "dnf", "rpm-ostree" or "none".
type Updates struct {
	Manager  string   `json:"manager"`
	Count    *int     `json:"count,omitempty"` // absent when it could not be counted
	Packages []string `json:"packages,omitempty"`
	Staged   *bool    `json:"staged,omitempty"`  // rpm-ostree: a deployment waits for the next boot
	Version  string   `json:"version,omitempty"` // rpm-ostree: the booted version
	Cached   string   `json:"cached,omitempty"`  // rpm-ostree: the version a cached check found
}

// Result is what the helper publishes for one action (result-<action>.json, 0644).
type Result struct {
	ID      string   `json:"id"`
	Action  string   `json:"action"`
	Unit    string   `json:"unit,omitempty"`
	Done    int64    `json:"done"`    // Unix seconds
	Outcome string   `json:"outcome"` // ok, refused, stale, failed, rebooting
	Reason  string   `json:"reason,omitempty"`
	Units   []string `json:"units,omitempty"` // restart: the units restarted
	Tasks   []Task   `json:"tasks,omitempty"`
	Journal []Line   `json:"journal,omitempty"`
	Updates *Updates `json:"updates,omitempty"`
}

// Outcomes.
const (
	OutOK        = "ok"
	OutRefused   = "refused"
	OutStale     = "stale"
	OutFailed    = "failed"
	OutRebooting = "rebooting"
)
