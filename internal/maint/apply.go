//go:build !router

package maint

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
)

// Status is what the helper publishes for nmbd (read only there).
type Status struct {
	Checked    int64     `json:"checked"` // Unix seconds of the audit
	LastID     string    `json:"last_id,omitempty"`
	LastAction string    `json:"last_action,omitempty"`
	LastResult string    `json:"last_result,omitempty"` // done, refused, failed
	Reason     string    `json:"reason,omitempty"`      // a code, never a message of a program
	Seen       string    `json:"seen,omitempty"`        // sum of the last request handled
	Services   []Service `json:"services"`
	Disks      []Disk    `json:"disks"`
	TimeSync   string    `json:"time_sync"` // yes, no, unknown
	DNS        string    `json:"dns"`       // ok, failed
	Sysctl     Tuning    `json:"sysctl"`
	Drivers    Drivers   `json:"drivers"`
	Heal       *Heal     `json:"heal,omitempty"` // self-heal (package HEAL); absent from an older helper
	// Boot is the last import of the boot partition's nmb.conf (package MISCGAPS b).
	Boot *BootReport `json:"boot,omitempty"`
}

// Service is one NMB unit: its ActiveState, whether it is installed, and its memory and CPU time
// as systemd counts them (MemoryCurrent, CPUUsageNSec; package BOTP). A figure systemd does not
// have (accounting off, the unit not running) is absent, never 0.
type Service struct {
	Unit     string  `json:"unit"`
	Loaded   bool    `json:"loaded"`
	Active   string  `json:"active"` // active, inactive, failed, activating, … or unknown
	MemBytes *uint64 `json:"mem_bytes,omitempty"`
	CPUNs    *uint64 `json:"cpu_ns,omitempty"`
}

// Disk is the free room of one of the box's folders. ReadOnly marks a read-only image (an
// ostree/composefs root, erofs, squashfs, a read-only mount): it is always "full", so its free
// room says nothing about the box; the writable data folders are judged instead.
type Disk struct {
	Path     string `json:"path"`
	FreeMiB  uint64 `json:"free_mib"`
	FreePct  uint64 `json:"free_pct"`
	ReadOnly bool   `json:"read_only"`
}

// Tuning is the kernel tuning: the current values of the allow-list and the backup of the
// values before the first change (none when nothing was changed).
type Tuning struct {
	Current map[string]string `json:"current"`
	Backup  map[string]string `json:"backup,omitempty"`
}

// Drivers is the drivers report: firmware the kernel asked for and did not find, and devices
// that no driver took. Nothing is downloaded or installed.
type Drivers struct {
	MissingFirmware []string `json:"missing_firmware"`
	Unbound         []Device `json:"unbound"`
}

// Device is a device without a driver: its bus, its name in the bus and its modalias.
type Device struct {
	Bus      string `json:"bus"`
	Name     string `json:"name"`
	Modalias string `json:"modalias"`
}

// System is the machine as the helper sees it (fixed programs and paths; a fake in tests).
type System interface {
	Services() []Service
	Restart(unit string) error
	Disks() []Disk
	TimeSync() string
	DNS() string
	ReadSysctl(key string) (string, error)
	WriteSysctl(key, value string) error
	Drivers() Drivers
	Now() int64
	// RemoveFile removes one file of ResetFiles (a missing one is done); ResetRestart restarts a
	// unit of ResetUnitAllowed (package RESET).
	RemoveFile(path string) error
	ResetRestart(unit string) error
}

// Store keeps the helper's backup and status.
type Store interface {
	LoadBackup() (map[string]string, bool)
	SaveBackup(map[string]string) error
	ClearBackup() error
	LoadStatus() Status
	SaveStatus(Status) error
}

// Applier is the root helper's logic.
type Applier struct {
	Sys   System
	Store Store
	Heal  *Healer       // self-heal (package HEAL); nil: none
	Boot  *BootImporter // the boot partition's nmb.conf (package MISCGAPS b); nil: none
	Crash *CrashScanner // the other services' crash traces (package LEFTOVERS-1); nil: none
}

// Reason codes.
const (
	ReasonBadRequest = "bad_request"
	ReasonNoBackup   = "no_backup"
	ReasonWrite      = "write_failed"
	ReasonRestart    = "restart_failed"
	ReasonSave       = "backup_failed"
)

// Run handles one request (b may be empty: an audit only) and publishes the status. A request
// already handled (same bytes) is not done twice.
func (a *Applier) Run(b []byte) Status {
	prev := a.Store.LoadStatus()
	st := Status{LastID: prev.LastID, LastAction: prev.LastAction, LastResult: prev.LastResult, Reason: prev.Reason, Seen: prev.Seen,
		Boot: prev.Boot}
	if len(b) > 0 {
		sum := sha256.Sum256(b)
		seen := hex.EncodeToString(sum[:8])
		if seen != prev.Seen {
			st.Seen = seen
			w, err := ParseWant(b)
			if err != nil {
				st.LastID, st.LastAction, st.LastResult, st.Reason = "", "", "refused", ReasonBadRequest
			} else {
				st.LastID, st.LastAction = w.ID, w.Action
				st.LastResult, st.Reason = a.handle(w)
			}
		}
	}
	a.audit(&st)
	if a.Boot != nil {
		if r := a.Boot.Run(); r != nil {
			r.At = a.Sys.Now()
			st.Boot = r
		}
	}
	if a.Crash != nil {
		a.Crash.Run()
	}
	if a.Heal != nil {
		h := a.Heal.Run(a.Sys, a.Sys.Now())
		st.Heal = &h
	}
	_ = a.Store.SaveStatus(st)
	return st
}

func (a *Applier) handle(w Want) (string, string) {
	if res, why, ok := a.Heal.Request(w, a.Sys.Now()); ok {
		return res, why
	}
	switch w.Action {
	case ActSettingsRestore, ActAutoPolicy:
		return "refused", ReasonBadRequest // no self-heal in this helper
	case ActRestart:
		res, why := "done", ""
		if a.Sys.Restart(w.Unit) != nil {
			res, why = "failed", ReasonRestart
		}
		a.Heal.Noted(w, a.Sys.Now(), res, why)
		return res, why
	case ActSysctlApply:
		return a.apply(w.Sysctl)
	case ActSysctlRevert:
		return a.revert()
	case ActFactoryReset:
		return a.factoryReset(w.Clear)
	}
	return "done", ""
}

// apply keeps the values before the first change (merged with an earlier backup, which wins),
// then writes the new ones. A failed write puts back the values this call changed.
func (a *Applier) apply(m map[string]string) (string, string) {
	backup, _ := a.Store.LoadBackup()
	if backup == nil {
		backup = map[string]string{}
	}
	before := map[string]string{}
	for _, k := range sortedKeys(m) {
		v, err := a.Sys.ReadSysctl(k)
		if err != nil {
			return "failed", ReasonWrite
		}
		before[k] = v
		if _, kept := backup[k]; !kept {
			backup[k] = v
		}
	}
	if a.Store.SaveBackup(backup) != nil {
		return "failed", ReasonSave
	}
	var done []string
	for _, k := range sortedKeys(m) {
		if err := a.Sys.WriteSysctl(k, m[k]); err != nil {
			for _, d := range done {
				_ = a.Sys.WriteSysctl(d, before[d])
			}
			return "failed", ReasonWrite
		}
		done = append(done, k)
	}
	return "done", ""
}

// revert writes every backed-up value back and drops the backup when all writes worked.
func (a *Applier) revert() (string, string) {
	backup, ok := a.Store.LoadBackup()
	if !ok || len(backup) == 0 {
		return "refused", ReasonNoBackup
	}
	var failed error
	for _, k := range sortedKeys(backup) {
		if ProcPath(k) == "" {
			continue // a key that left the allow-list is never written
		}
		if err := a.Sys.WriteSysctl(k, backup[k]); err != nil {
			failed = errors.Join(failed, err)
		}
	}
	if failed != nil {
		return "failed", ReasonWrite
	}
	_ = a.Store.ClearBackup()
	return "done", ""
}

func (a *Applier) audit(st *Status) {
	st.Checked = a.Sys.Now()
	st.Services = a.Sys.Services()
	st.Disks = a.Sys.Disks()
	st.TimeSync = a.Sys.TimeSync()
	st.DNS = a.Sys.DNS()
	st.Drivers = a.Sys.Drivers()
	st.Sysctl.Current = map[string]string{}
	for _, k := range SysctlKeys() {
		if v, err := a.Sys.ReadSysctl(k); err == nil {
			st.Sysctl.Current[k] = v
		}
	}
	if b, ok := a.Store.LoadBackup(); ok {
		st.Sysctl.Backup = b
	}
}
