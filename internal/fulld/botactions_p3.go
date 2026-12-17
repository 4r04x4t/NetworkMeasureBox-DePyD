//go:build !router

package fulld

import (
	"context"

	"nmb/internal/adblock/ctlproto"
	"nmb/internal/botstat"
	"nmb/internal/clock"
	"nmb/internal/dyndns"
	"nmb/internal/ipc"
	"nmb/internal/obs/log"
)

const (
	eventBotAdblock    = "bot_adblock_action"
	eventBotDyndns     = "bot_dyndns_action"
	eventBotVPNAct     = "bot_vpn_action"
	eventBotBackupSend = "bot_backup_send"
)

type botP3Actions struct {
	clk     clock.Clock
	p       Places
	backups storedBackups
	audit   func(event, action string)
}

func (p Places) newBotP3(clk clock.Clock, backups storedBackups) *botP3Actions {
	lg := p.logger()
	return &botP3Actions{
		clk:     clk,
		p:       p,
		backups: backups,
		audit: func(event, action string) {
			if lg == nil {
				return
			}
			switch event { // loglint: constant event code at each call
			case eventBotAdblock:
				lg.Info(eventBotAdblock, "owner action from the bot", log.Str("action", action))
			case eventBotDyndns:
				lg.Info(eventBotDyndns, "owner action from the bot", log.Str("action", action))
			case eventBotVPNAct:
				lg.Info(eventBotVPNAct, "owner action from the bot", log.Str("action", action))
			case eventBotBackupSend:
				lg.Info(eventBotBackupSend, "owner action from the bot", log.Str("action", action))
			}
		},
	}
}

func (b *botP3Actions) verbs(wrap func(string, ipc.Handler) ipc.Verb) []ipc.Verb {
	if b == nil {
		return nil
	}
	return []ipc.Verb{
		wrap(botstat.VerbAdblockAct, b.adblockAct),
		wrap(botstat.VerbDyndnsAct, b.dyndnsAct),
		wrap(botstat.VerbVPNAct, b.vpnAct),
		wrap(botstat.VerbBackupSend, b.backupSend),
	}
}

func (b *botP3Actions) adblockAct(ctx context.Context, r *ipc.Request) (any, error) {
	var args botstat.ActionArgs
	if err := r.Decode(&args); err != nil {
		return nil, err
	}
	var req ctlproto.Request
	switch args.Action {
	case "on", "off":
		req = ctlproto.Request{Verb: "set_state", State: args.Action}
	case "update":
		req = ctlproto.Request{Verb: "update"}
	default:
		return botstat.Done{Code: codeNotAllowed}, nil
	}
	rep, err := adblockCall(ctx, b.clk, req)
	if err != nil || !rep.OK {
		code := rep.Code
		if code == "" {
			code = codeFailed
		}
		return botstat.Done{Code: code}, nil
	}
	b.audit(eventBotAdblock, args.Action)
	return botstat.Done{Done: true}, nil
}

func (b *botP3Actions) dyndnsAct(ctx context.Context, r *ipc.Request) (any, error) {
	var args botstat.ActionArgs
	if err := r.Decode(&args); err != nil {
		return nil, err
	}
	st := dyndnsStore{b.p}
	s, err := st.Load()
	if err != nil {
		return botstat.Done{Code: codeFailed}, nil
	}
	switch args.Action {
	case "on", "off":
		s.Enabled = args.Action == "on"
		if err := st.Save(s); err != nil {
			return botstat.Done{Code: codeFailed}, nil
		}
		if b.p.dyn != nil {
			if u := b.p.dyn.u.Load(); u != nil {
				u.Wake()
			}
		}
	case "update":
		if !s.Enabled || !s.Ready() || b.p.dyn == nil {
			return botstat.Done{Code: codeFailed}, nil
		}
		u := b.p.dyn.u.Load()
		if u == nil {
			return botstat.Done{Code: codeFailed}, nil
		}
		u.Once(ctx, s)
	default:
		return botstat.Done{Code: codeNotAllowed}, nil
	}
	_ = dyndns.Defaults()
	b.audit(eventBotDyndns, args.Action)
	return botstat.Done{Done: true}, nil
}

func (b *botP3Actions) vpnAct(ctx context.Context, r *ipc.Request) (any, error) {
	var args botstat.ActionArgs
	if err := r.Decode(&args); err != nil {
		return nil, err
	}
	if args.Action != "start" && args.Action != "stop" {
		return botstat.Done{Code: codeNotAllowed}, nil
	}
	ok, code, err := wgVerb(ctx, b.clk, args.Action)
	if err != nil || !ok {
		if code == "" {
			code = codeFailed
		}
		return botstat.Done{Code: code}, nil
	}
	b.audit(eventBotVPNAct, args.Action)
	return botstat.Done{Done: true}, nil
}

func (b *botP3Actions) backupSend(ctx context.Context, _ *ipc.Request) (any, error) {
	if b.backups == nil {
		return botstat.BackupExport{}, ipc.NewError(ipc.CodeUnavailable, "backups_unavailable")
	}
	data, err := b.backups.ExportJSON(ctx)
	if err != nil {
		return botstat.BackupExport{}, err
	}
	b.audit(eventBotBackupSend, "json")
	return botstat.BackupExport{Name: "nmb-backup.json", Data: data}, nil
}
