//go:build !router

package fulld

import (
	"context"

	"nmb/internal/botstat"
	"nmb/internal/ipc"
	"nmb/internal/netdsvc"
)

// The bot's /mode verbs (package MODE-AUTO; internal/botstat/netmode.go): the running mode and
// network.mode from nmb-netd's status; a choice of network.mode through nmb-netd's timed
// settings change (undone after 300 s unless kept), the same path as the page's. nmbd checks
// the value, nmb-netd checks it again; each change is audited.

const eventBotMode = "bot_network_mode"

// botMode are the parts behind the verbs; a seam for the tests.
type botMode struct {
	read  func(ctx context.Context) (netdsvc.Status, error)
	call  func(ctx context.Context, r netdsvc.NetRequest) (netdsvc.NetReply, error)
	newID func() (string, error)
	audit func(event string, kv ...string)
}

func (b botMode) status(ctx context.Context, _ *ipc.Request) (any, error) {
	st, err := b.read(ctx)
	if err != nil || st.Mode == nil {
		return botstat.Mode{}, nil
	}
	m := botstat.Mode{Known: true, Active: st.Mode.Active, Pending: st.Mode.Pending != nil}
	if c := st.Choice; c != nil {
		m.Choice, m.Reason, m.WaitS = c.Choice, c.Reason, max(0, min(c.WaitS, 1<<20))
	}
	if !m.Check() {
		return botstat.Mode{}, nil
	}
	return m, nil
}

func (b botMode) choose(ctx context.Context, r *ipc.Request) (any, error) {
	var args botstat.ModeArgs
	if err := r.Decode(&args); err != nil {
		return nil, err
	}
	if !botstat.ModeChoiceOK(args.Mode) {
		return botstat.ModeDone{Code: codeNotAllowed}, nil
	}
	id, err := b.newID()
	if err != nil {
		return botstat.ModeDone{Code: codeFailed}, nil
	}
	a, err := b.call(ctx, netdsvc.NetRequest{Op: netdsvc.OpNetSet, ChangeID: id, Values: map[string]string{"mode": args.Mode}})
	return b.answer(a, err, id, args.Mode)
}

func (b botMode) keep(ctx context.Context, r *ipc.Request) (any, error) {
	var args botstat.KeepArgs
	if err := r.Decode(&args); err != nil {
		return nil, err
	}
	if !botstat.ChangeIDOK(args.ChangeID) {
		return botstat.ModeDone{Code: codeNotAllowed}, nil
	}
	a, err := b.call(ctx, netdsvc.NetRequest{Op: netdsvc.OpNetConfirm, ChangeID: args.ChangeID})
	return b.answer(a, err, "", "keep")
}

func (b botMode) answer(a netdsvc.NetReply, err error, id, what string) (any, error) {
	switch {
	case err != nil:
		return botstat.ModeDone{Code: codeFailed}, nil
	case !a.Applied:
		d := botstat.ModeDone{Code: a.Code}
		if !d.Check() {
			d.Code = codeFailed
		}
		return d, nil
	}
	b.audit(eventBotMode, "mode", what)
	return botstat.ModeDone{Done: true, ChangeID: id, ConfirmBy: max(0, min(a.ConfirmBy, 1<<40))}, nil
}

// verbs are the three verbs over b.
func (b botMode) verbs(v func(name string, h ipc.Handler) ipc.Verb) []ipc.Verb {
	return []ipc.Verb{v(botstat.VerbModeStatus, b.status), v(botstat.VerbModeChoose, b.choose), v(botstat.VerbModeKeep, b.keep)}
}
