//go:build !router

package nmbdctl

import (
	"context"
	"time"

	"nmb/internal/botstat"
	"nmb/internal/ipc"
)

// The status summaries (package BOTP, slice 2; internal/botstat): one call each, the answer
// held to its form before the bot shows it.

// checker is an answer of botstat that can check itself.
type checker interface{ Check() bool }

// stat calls the read-only verb and decodes its answer into out (a pointer to a botstat value).
func (l Link) stat(ctx context.Context, verb string, out checker) error {
	return l.call(ctx, verb, nil, runTimeout, out)
}

// call calls verb with args (nil: none) and holds its answer to its form.
func (l Link) call(ctx context.Context, verb string, args any, wait time.Duration, out checker) error {
	cl, err := l.dial(ctx, []ipc.Spec{{Name: verb, AnswerTimeout: wait}})
	if err != nil {
		return err
	}
	defer func() { _ = cl.Close() }()
	if err := cl.Call(ctx, verb, args, out); err != nil {
		return callError(err)
	}
	if !out.Check() {
		return ErrBadAnswer
	}
	return nil
}

// Wifi asks for wifi.status.
func (l Link) Wifi(ctx context.Context) (botstat.Wifi, error) {
	var v botstat.Wifi
	return v, l.stat(ctx, botstat.VerbWifi, &v)
}

// VPNStatus asks for vpn.status.
func (l Link) VPNStatus(ctx context.Context) (botstat.VPN, error) {
	var v botstat.VPN
	return v, l.stat(ctx, botstat.VerbVPN, &v)
}

// Adblock asks for adblock.status.
func (l Link) Adblock(ctx context.Context) (botstat.Adblock, error) {
	var v botstat.Adblock
	return v, l.stat(ctx, botstat.VerbAdblock, &v)
}

// Dyndns asks for dyndns.status.
func (l Link) Dyndns(ctx context.Context) (botstat.Dyndns, error) {
	var v botstat.Dyndns
	return v, l.stat(ctx, botstat.VerbDyndns, &v)
}

// Drivers asks for drivers.status.
func (l Link) Drivers(ctx context.Context) (botstat.Drivers, error) {
	var v botstat.Drivers
	return v, l.stat(ctx, botstat.VerbDrivers, &v)
}

// Health asks for health.status.
func (l Link) Health(ctx context.Context) (botstat.Health, error) {
	var v botstat.Health
	return v, l.stat(ctx, botstat.VerbHealth, &v)
}

// Heal asks for heal.status (package HEAL).
func (l Link) Heal(ctx context.Context) (botstat.Heal, error) {
	var v botstat.Heal
	return v, l.stat(ctx, botstat.VerbHeal, &v)
}

// HealRequest asks nmbd to write one self-heal request for the maintenance helper.
func (l Link) HealRequest(ctx context.Context, a botstat.HealArgs) (botstat.HealAnswer, error) {
	var v botstat.HealAnswer
	if !a.Valid() {
		return v, ErrBadAnswer
	}
	cl, err := l.dial(ctx, []ipc.Spec{{Name: botstat.VerbHealRequest, AnswerTimeout: runTimeout}})
	if err != nil {
		return v, err
	}
	defer func() { _ = cl.Close() }()
	if err := cl.Call(ctx, botstat.VerbHealRequest, a, &v); err != nil {
		return v, callError(err)
	}
	if !v.Check() {
		return v, ErrBadAnswer
	}
	return v, nil
}

// The owner's service commands (package BOTP, slice 3). An action may take a while (a purge of
// a large history): actionTimeout is nmbd's own bound and some more.
const actionTimeout = 150 * time.Second

// Services asks for services.status.
func (l Link) Services(ctx context.Context) (botstat.Services, error) {
	var v botstat.Services
	return v, l.stat(ctx, botstat.VerbServices, &v)
}

// Restart asks nmbd to have one unit of the fixed list restarted.
func (l Link) Restart(ctx context.Context, unit string) (botstat.Done, error) {
	var v botstat.Done
	return v, l.call(ctx, botstat.VerbRestart, botstat.RestartArgs{Unit: unit}, actionTimeout, &v)
}

// Reboot asks nmbd to request a system reboot through the sysact helper.
func (l Link) Reboot(ctx context.Context) (botstat.Done, error) {
	var v botstat.Done
	return v, l.call(ctx, botstat.VerbReboot, nil, actionTimeout, &v)
}

// Backups asks for backup.list.
func (l Link) Backups(ctx context.Context) (botstat.Backups, error) {
	var v botstat.Backups
	return v, l.stat(ctx, botstat.VerbBackups, &v)
}

// SaveBackup asks for backup.save.
func (l Link) SaveBackup(ctx context.Context) (botstat.Done, error) {
	var v botstat.Done
	return v, l.call(ctx, botstat.VerbBackupSave, nil, actionTimeout, &v)
}

// Purge asks for history.purge of the measured rows older than days.
func (l Link) Purge(ctx context.Context, days int) (botstat.Done, error) {
	var v botstat.Done
	return v, l.call(ctx, botstat.VerbPurge, botstat.PurgeArgs{Days: days}, actionTimeout, &v)
}

// Mode asks for netmode.status.
func (l Link) Mode(ctx context.Context) (botstat.Mode, error) {
	var v botstat.Mode
	return v, l.stat(ctx, botstat.VerbModeStatus, &v)
}

// ChooseMode asks for netmode.choose: network.mode set, undone unless kept.
func (l Link) ChooseMode(ctx context.Context, m string) (botstat.ModeDone, error) {
	var v botstat.ModeDone
	return v, l.call(ctx, botstat.VerbModeChoose, botstat.ModeArgs{Mode: m}, actionTimeout, &v)
}

// KeepMode asks for netmode.keep of a change.
func (l Link) KeepMode(ctx context.Context, id string) (botstat.ModeDone, error) {
	var v botstat.ModeDone
	return v, l.call(ctx, botstat.VerbModeKeep, botstat.KeepArgs{ChangeID: id}, actionTimeout, &v)
}

// AdblockAct asks nmbd to run adblock.act (on, off, update).
func (l Link) AdblockAct(ctx context.Context, action string) (botstat.Done, error) {
	var v botstat.Done
	return v, l.call(ctx, botstat.VerbAdblockAct, botstat.ActionArgs{Action: action}, actionTimeout, &v)
}

// DyndnsAct asks nmbd to run dyndns.act (on, off, update).
func (l Link) DyndnsAct(ctx context.Context, action string) (botstat.Done, error) {
	var v botstat.Done
	return v, l.call(ctx, botstat.VerbDyndnsAct, botstat.ActionArgs{Action: action}, actionTimeout, &v)
}

// VPNAct asks nmbd to run vpn.act (start, stop).
func (l Link) VPNAct(ctx context.Context, action string) (botstat.Done, error) {
	var v botstat.Done
	return v, l.call(ctx, botstat.VerbVPNAct, botstat.ActionArgs{Action: action}, actionTimeout, &v)
}

// BackupExport asks nmbd for a redacted JSON backup snapshot.
func (l Link) BackupExport(ctx context.Context) (botstat.BackupExport, error) {
	var v botstat.BackupExport
	return v, l.call(ctx, botstat.VerbBackupSend, nil, actionTimeout, &v)
}
