//go:build !router

package fulld

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"time"

	"nmb/internal/botstat"
	"nmb/internal/clock"
	"nmb/internal/ipc"
	"nmb/internal/maint"
	"nmb/internal/netdsvc"
	"nmb/internal/obs/log"
	"nmb/internal/routerd"
	"nmb/internal/statefile/kernrand"
	"nmb/internal/store"
	"nmb/internal/store/sqlite"
	"nmb/internal/web/api/backup"
)

// The bot's service verbs (package BOTP, slice 3; internal/botstat): the NMB services' state,
// memory and CPU time from the maintenance helper's audit; a restart of one unit of the
// helper's fixed list through its request file; the stored backups and a new one through the
// backup area's own path; a purge of measured rows through the store. Callers: root, and the
// bot through openToBot. Every action is audited in nmbd's log. The bot asks the owner to
// confirm before it calls an action verb.

// botActionBound bounds one action (a purge of a large history takes a while).
const botActionBound = 2 * time.Minute

// Audit events of the actions (codes and numbers only).
const (
	eventBotRestart = "bot_service_restart"
	eventBotBackup  = "bot_backup_stored"
	eventBotPurge   = "bot_history_purge"
)

// Refusal codes of the actions.
const (
	codeNotAllowed = "not_allowed"
	codeBadDays    = "bad_days"
	codeUnsynced   = "clock_unsynced"
	codeFailed     = "failed"
)

// storedBackups is the backup area's stored backups (*backup.Area).
type storedBackups interface {
	StoredList() ([]backup.StoredEntry, error)
	SaveStored(ctx context.Context, by string) (int, error)
}

// botActions are the parts behind the verbs; a seam for the tests.
type botActions struct {
	status  func() (maint.Status, error)
	want    func(b []byte) error
	random  func(p []byte) error
	backups storedBackups // nil: none on this box
	purge   func(ctx context.Context, days int) (int64, error)
	audit   func(event string, kv ...string)
	mode    *botMode // nil: no /mode verbs
	clk     clock.Clock
}

// realBotActions are the box's parts over the store db.
func (p Places) realBotActions(clk clock.Clock, db *sqlite.Store) botActions {
	lg := p.logger()
	a := botActions{
		clk:    clk,
		status: func() (maint.Status, error) { return maint.ReadStatus(maint.StatusFile()) },
		want:   func(b []byte) error { return writeWant(filepath.Join(p.StateRoot, folderName, maintFolder), b) },
		random: kernrand.Read,
		audit: func(event string, kv ...string) {
			if lg == nil {
				return
			}
			var fs []log.Field
			for i := 0; i+1 < len(kv); i += 2 {
				fs = append(fs, log.Str(kv[i], kv[i+1]))
			}
			switch event { // loglint: each event code a constant at its call
			case eventBotRestart:
				lg.Info(eventBotRestart, "owner action from the bot", fs...)
			case eventBotBackup:
				lg.Info(eventBotBackup, "owner action from the bot", fs...)
			case eventBotPurge:
				lg.Info(eventBotPurge, "owner action from the bot", fs...)
			case eventBotMode:
				lg.Info(eventBotMode, "owner action from the bot", fs...)
			}
		},
	}
	a.mode = &botMode{audit: a.audit, newID: newChangeID,
		read: func(ctx context.Context) (netdsvc.Status, error) { return netdsvc.Read(ctx, netdDial, clk) },
		call: func(ctx context.Context, r netdsvc.NetRequest) (netdsvc.NetReply, error) {
			return netdsvc.CallNet(ctx, netdDial, clk, r)
		}}
	if ar, err := backup.New(p.backupDeps(netdDial, clk, nil)); err == nil {
		a.backups = ar
	}
	if db != nil {
		a.purge = func(ctx context.Context, days int) (int64, error) {
			r, err := db.Purge(ctx, clk.Wall(), syncedNow(), days)
			var n int64
			for _, v := range r {
				n += v
			}
			return n, err
		}
	}
	return a
}

// logger is nmbd's own log; nil: none.
func (p Places) logger() *log.Logger {
	if p.log == nil {
		return nil
	}
	return p.log.Logger()
}

// verbs are the five verbs over a.
func (a botActions) verbs() []ipc.Verb {
	callers := ipc.Callers{Components: []string{routerd.RootComponent}}
	v := func(name string, h ipc.Handler) ipc.Verb {
		return ipc.Verb{Spec: ipc.Spec{Name: name, Callers: callers, AnswerTimeout: botActionBound}, Handle: func(ctx context.Context, r *ipc.Request) (any, error) {
			ctx, cancel := a.clk.WithTimeout(ctx, botActionBound)
			defer cancel()
			return h(ctx, r)
		}}
	}
	out := []ipc.Verb{
		v(botstat.VerbServices, func(context.Context, *ipc.Request) (any, error) { return a.services(), nil }),
		v(botstat.VerbRestart, a.restart),
		v(botstat.VerbBackups, func(context.Context, *ipc.Request) (any, error) { return a.backupList() }),
		v(botstat.VerbBackupSave, a.backupSave),
		v(botstat.VerbPurge, a.purgeDays),
	}
	if a.mode != nil {
		out = append(out, a.mode.verbs(v)...)
	}
	return out
}

func (a botActions) services() botstat.Services {
	st, err := a.status()
	if err != nil {
		return botstat.Services{Units: []botstat.Unit{}}
	}
	out := botstat.Services{Known: true, Checked: max(0, min(st.Checked, 1<<40)), Units: []botstat.Unit{}}
	for _, s := range st.Services {
		if !botstat.UnitAllowed(s.Unit) {
			continue // the helper's file is read as untrusted: only the fixed list passes
		}
		out.Units = append(out.Units, botstat.Unit{Unit: s.Unit, Loaded: s.Loaded, Active: word(s.Active, "unknown"), MemBytes: s.MemBytes, CPUNs: s.CPUNs})
	}
	return out
}

// restart writes the helper's request for one allow-listed unit (checked here and again by the
// helper); never a pid, never another unit.
func (a botActions) restart(_ context.Context, r *ipc.Request) (any, error) {
	var args botstat.RestartArgs
	if err := r.Decode(&args); err != nil {
		return nil, err
	}
	if !botstat.UnitAllowed(args.Unit) {
		return botstat.Done{Code: codeNotAllowed}, nil
	}
	_, err := sendWant(a.random, a.want, maint.Want{By: maint.ByBot, Action: maint.ActRestart, Unit: args.Unit})
	if errors.Is(err, errWantRefused) {
		return botstat.Done{Code: codeNotAllowed}, nil
	}
	if err != nil {
		return botstat.Done{Code: codeFailed}, nil
	}
	a.audit(eventBotRestart, "unit", args.Unit)
	return botstat.Done{Done: true}, nil
}

func (a botActions) backupList() (botstat.Backups, error) {
	out := botstat.Backups{Max: backup.MaxStored, Stored: []botstat.Backup{}}
	if a.backups == nil {
		return out, errors.New("fulld: no stored backups")
	}
	l, err := a.backups.StoredList()
	if err != nil {
		return out, err
	}
	for _, e := range l {
		out.Stored = append(out.Stored, botstat.Backup{Slot: e.Slot, Made: e.Made, Bytes: e.Bytes})
	}
	return out, nil
}

func (a botActions) backupSave(ctx context.Context, _ *ipc.Request) (any, error) {
	if a.backups == nil {
		return botstat.Done{Code: codeFailed}, nil
	}
	slot, err := a.backups.SaveStored(ctx, botstat.VerbBackupSave)
	if err != nil {
		return botstat.Done{Code: codeFailed}, nil
	}
	a.audit(eventBotBackup, "slot", strconv.Itoa(slot))
	return botstat.Done{Done: true, Slot: slot}, nil
}

func (a botActions) purgeDays(ctx context.Context, r *ipc.Request) (any, error) {
	var args botstat.PurgeArgs
	if err := r.Decode(&args); err != nil {
		return nil, err
	}
	if !botstat.PurgeDaysOK(args.Days) {
		return botstat.Done{Code: codeBadDays}, nil
	}
	if a.purge == nil {
		return botstat.Done{Code: codeFailed}, nil
	}
	n, err := a.purge(ctx, args.Days)
	var se *store.Error
	switch {
	case errors.As(err, &se) && se.Code == codeUnsynced:
		return botstat.Done{Code: codeUnsynced}, nil
	case err != nil:
		a.audit(eventBotPurge, "days", strconv.Itoa(args.Days), "result", codeFailed, "rows", strconv.FormatInt(n, 10))
		return botstat.Done{Code: codeFailed}, nil
	}
	a.audit(eventBotPurge, "days", strconv.Itoa(args.Days), "result", "done", "rows", strconv.FormatInt(n, 10))
	return botstat.Done{Done: true, Rows: n}, nil
}
