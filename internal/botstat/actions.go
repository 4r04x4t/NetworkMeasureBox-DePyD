//go:build !router

package botstat

import "nmb/internal/maint"

// Package BOTP slice 3: the owner's service commands of Python's bot, native and narrow.
// services.status is the NMB services' state, memory and CPU time (the maintenance helper's
// audit, never another process); service.restart asks the helper to restart one unit of its
// fixed list (nmbd writes the request file, never a pid); backup.list and backup.save are the
// stored settings backups; history.purge deletes measured rows older than N days through the
// store's own delete. The bot asks for a confirmation tap before each action verb.

// The verbs.
const (
	VerbServices   = "services.status"
	VerbRestart    = "service.restart"
	VerbReboot     = "sys.reboot"
	VerbBackups    = "backup.list"
	VerbBackupSave = "backup.save"
	VerbBackupSend = "backup.send"
	VerbPurge      = "history.purge"
	VerbAdblockAct = "adblock.act"
	VerbDyndnsAct  = "dyndns.act"
	VerbVPNAct     = "vpn.act"
)

// ActionVerbs lists the slice's verbs (the bot's allow-list and the tests).
func ActionVerbs() []string {
	return []string{
		VerbServices, VerbRestart, VerbReboot, VerbBackups, VerbBackupSave, VerbBackupSend,
		VerbPurge, VerbAdblockAct, VerbDyndnsAct, VerbVPNAct, VerbModeStatus, VerbModeChoose, VerbModeKeep,
	}
}

// Bounds of a purge (the store's own).
const (
	PurgeMinDays = 1
	PurgeMaxDays = 3650
	maxUnits     = 64
	maxSlots     = 16
	maxBytes     = 1 << 50
)

// Unit is one NMB service: whether it is installed, its ActiveState and, when systemd counts
// them, its memory in bytes and CPU time in nanoseconds (absent: not counted).
type Unit struct {
	Unit     string  `json:"unit"`
	Loaded   bool    `json:"loaded"`
	Active   string  `json:"active"`
	MemBytes *uint64 `json:"mem_bytes,omitempty"`
	CPUNs    *uint64 `json:"cpu_ns,omitempty"`
}

// Services is the helper's last audit: Known false when it could not be read; Checked its
// wall seconds.
type Services struct {
	Known   bool   `json:"known"`
	Checked int64  `json:"checked,omitempty"`
	Units   []Unit `json:"units"`
}

// RestartArgs names the unit (one of Restartable).
type RestartArgs struct {
	Unit string `json:"unit"`
}

// PurgeArgs is the purge's days.
type PurgeArgs struct {
	Days int `json:"days"`
}

// ActionArgs names one subcommand action (on, off, update, start, stop).
type ActionArgs struct {
	Action string `json:"action"`
}

// BackupExport is a redacted backup JSON payload for /backup send.
type BackupExport struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}

// Check holds an answer to its form.
func (b BackupExport) Check() bool {
	return plain(b.Name, 64, false) && len(b.Data) > 0 && len(b.Data) <= 4<<20
}

// Done is an action's answer: Done, or the refusal's Code; Rows a purge's deleted rows, Slot a
// saved backup's slot.
type Done struct {
	Done bool   `json:"done"`
	Code string `json:"code,omitempty"`
	Rows int64  `json:"rows,omitempty"`
	Slot int    `json:"slot,omitempty"`
}

// Backup is one stored backup: its slot, when it was made (wall seconds) and its size.
type Backup struct {
	Slot  int   `json:"slot"`
	Made  int64 `json:"made_ts"`
	Bytes int   `json:"bytes"`
}

// Backups is the stored backups and how many slots there are.
type Backups struct {
	Max    int      `json:"max"`
	Stored []Backup `json:"stored"`
}

// Restartable are the units a restart may name: the maintenance helper's fixed list.
func Restartable() []string { return maint.Units() }

// UnitAllowed reports whether u is in Restartable.
func UnitAllowed(u string) bool { return maint.UnitAllowed(u) }

// PurgeDaysOK reports whether days is within the bounds.
func PurgeDaysOK(days int) bool { return days >= PurgeMinDays && days <= PurgeMaxDays }

// Check holds an answer to its form: only allow-listed units, each once.
func (s Services) Check() bool {
	if len(s.Units) > maxUnits || !in(s.Checked, maxTS) {
		return false
	}
	seen := map[string]bool{}
	for _, u := range s.Units {
		if !UnitAllowed(u.Unit) || seen[u.Unit] || !code(u.Active) {
			return false
		}
		seen[u.Unit] = true
	}
	return true
}

// Check holds an answer to its form.
func (d Done) Check() bool {
	return optCode(d.Code) && d.Rows >= 0 && d.Slot >= 0 && d.Slot <= maxSlots && (!d.Done || d.Code == "")
}

// Check holds an answer to its form.
func (b Backups) Check() bool {
	if b.Max < 0 || b.Max > maxSlots || len(b.Stored) > maxSlots {
		return false
	}
	for _, s := range b.Stored {
		if s.Slot < 1 || s.Slot > maxSlots || !in(s.Made, maxTS) || s.Bytes < 0 || int64(s.Bytes) > maxBytes {
			return false
		}
	}
	return true
}
