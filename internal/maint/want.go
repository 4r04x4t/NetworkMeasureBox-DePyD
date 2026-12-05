//go:build !router

// Package maint is the box's maintenance (package G6; Python nmb/common/heal.py, /api/heal/*,
// bin/nmb-heal, bin/nmb-driver): an audit of the NMB services, disk, time sync and DNS; the one
// safe fix (restarting an NMB service of a fixed list); kernel tuning from an allow-list with a
// backup and a revert; a drivers report (missing firmware and devices without a driver, no
// download). nmbd (no right) writes a small request file; the root helper nmb-maint-apply
// (nmb-maint.path, oneshot) reads it as untrusted input, acts only on allow-listed names and
// values, and publishes a status file nmbd reads.
package maint

import (
	"bytes"
	"encoding/json"
	"errors"
	"sort"
)

// Actions of a request.
const (
	ActAudit        = "audit"
	ActRestart      = "restart"
	ActSysctlApply  = "sysctl_apply"
	ActSysctlRevert = "sysctl_revert"
	// ActSettingsRestore is tier 2: a settings file of SettingsFiles that fails its check is
	// put back from the last good copy the helper keeps.
	ActSettingsRestore = "settings_restore"
	// ActAutoPolicy sets the automatic tier 1 (Policy; off by default).
	ActAutoPolicy = "auto_policy"
	// ActFactoryReset removes the root-owned secrets of the parts in Clear (ResetParts) and
	// restarts nmbd (package RESET); nmbd has cleared its own files before it asks.
	ActFactoryReset = "factory_reset"
	WantMax         = 2048
	idLen           = 16
)

// Want is the request nmbd writes.
type Want struct {
	ID     string            `json:"id"`
	Action string            `json:"action"`
	Unit   string            `json:"unit,omitempty"`
	Sysctl map[string]string `json:"sysctl,omitempty"`
	File   string            `json:"file,omitempty"`
	Auto   *Policy           `json:"auto,omitempty"`
	Clear  []string          `json:"clear,omitempty"`
	By     string            `json:"by,omitempty"` // who asked: ByWeb or ByBot
}

// Who asked (the helper's own automatic steps are ByAuto, never in a request).
const (
	ByWeb  = "web"
	ByBot  = "bot"
	ByAuto = "auto"
)

// ErrWant is any request that is not exactly the closed form.
var ErrWant = errors.New("maint: request refused")

// ParseWant reads the request strictly: at most WantMax bytes, one object, known members only,
// a 16-hex id, a known action, an allow-listed unit for a restart, allow-listed keys and values
// for a sysctl change, nothing else beside each action.
func ParseWant(b []byte) (Want, error) {
	if len(b) > WantMax {
		return Want{}, ErrWant
	}
	d := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(b)))
	d.DisallowUnknownFields()
	var w Want
	if d.Decode(&w) != nil || d.More() || !IDOK(w.ID) {
		return Want{}, ErrWant
	}
	if w.By != "" && w.By != ByWeb && w.By != ByBot {
		return Want{}, ErrWant
	}
	if !wantShape(w) {
		return Want{}, ErrWant
	}
	return w, nil
}

// wantShape: each action carries exactly its own members, each checked.
func wantShape(w Want) bool {
	if w.Clear != nil && w.Action != ActFactoryReset {
		return false
	}
	need, known := actionMembers(w.Action)
	return known && w.members() == need && w.membersValid()
}

// wantMember is one optional member of a Want (Clear is checked apart: only a factory reset
// may carry it).
type wantMember uint8

const (
	memberUnit wantMember = 1 << iota
	memberSysctl
	memberFile
	memberAuto
)

// actionMembers is the exact set of members an action carries; false for an unknown action.
func actionMembers(action string) (wantMember, bool) {
	switch action {
	case ActAudit, ActSysctlRevert, ActFactoryReset:
		return 0, true
	case ActRestart:
		return memberUnit, true
	case ActSysctlApply:
		return memberSysctl, true
	case ActSettingsRestore:
		return memberFile, true
	case ActAutoPolicy:
		return memberAuto, true
	}
	return 0, false
}

// members is the set of members w carries.
func (w Want) members() wantMember {
	var m wantMember
	for _, p := range [...]struct {
		has bool
		bit wantMember
	}{{w.Unit != "", memberUnit}, {len(w.Sysctl) != 0, memberSysctl}, {w.File != "", memberFile}, {w.Auto != nil, memberAuto}} {
		if p.has {
			m |= p.bit
		}
	}
	return m
}

// membersValid checks the members of w's action (their presence is checked by wantShape).
func (w Want) membersValid() bool {
	switch w.Action {
	case ActRestart:
		return UnitAllowed(w.Unit)
	case ActSysctlApply:
		return CheckSysctl(w.Sysctl) == nil
	case ActSettingsRestore:
		return SettingAllowed(w.File)
	case ActAutoPolicy:
		return w.Auto.Valid()
	case ActFactoryReset:
		return ClearOK(w.Clear)
	}
	return true
}

// IDOK reports 16 lower-case hex digits.
func IDOK(id string) bool {
	if len(id) != idLen {
		return false
	}
	for i := range len(id) {
		if c := id[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Units are the NMB services the audit looks at and a fix may restart. nmbd itself is not in
// the list: the helper is started on nmbd's request, and restarting it would end the request.
func Units() []string {
	return []string{"nmb-netd.service", "nmb-adblock.service", "nmb-wg.service", "nmb-ookla.service", "nmb-bot.service",
		"nmb-addon-check.socket"}
}

// UnitAllowed reports whether u is in Units.
func UnitAllowed(u string) bool {
	for _, x := range Units() {
		if x == u {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
