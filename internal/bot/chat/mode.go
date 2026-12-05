//go:build !router

package chat

import (
	"context"
	"strconv"

	"nmb/internal/bot"
	"nmb/internal/bot/tgapi"
	"nmb/internal/botstat"
)

// /mode (package MODE-AUTO): the running network mode and network.mode, in auto with the
// decision's reason. /mode auto|standalone|router asks to confirm; the tap has nmbd set
// network.mode through nmb-netd's timed change, which is undone after 5 minutes unless the Keep
// button (/mode keep ID) keeps it, as on the page.

// ModeLink is a link that can ask for the mode verbs (nmbdctl.Link).
type ModeLink interface {
	Mode(ctx context.Context) (botstat.Mode, error)
	ChooseMode(ctx context.Context, m string) (botstat.ModeDone, error)
	KeepMode(ctx context.Context, id string) (botstat.ModeDone, error)
}

const (
	kindMode  = "mode"
	argKeep   = "keep"
	EventMode = "bot_network_mode"
)

// cmdMode: /mode, /mode CHOICE (asks to confirm), /mode go TOKEN (the tap), /mode keep ID.
func (b *Bot) cmdMode(ctx context.Context, chat int64, args []string, known bool) {
	x := b.tx(chat)
	ml, ok := b.cfg.Nmbd.(ModeLink)
	if !ok {
		b.reply(ctx, chat, x.fill("nmbd_unreachable"))
		return
	}
	switch {
	case len(args) == 0:
		b.modeStatus(ctx, chat, ml)
	case len(args) == 1 && botstat.ModeChoiceOK(args[0]):
		b.confirm(ctx, chat, kindMode, args[0], known, x.fill("mode_confirm", "{choice}", modeWord(x, args[0])), "/mode go ")
	case len(args) == 2 && args[0] == argGo:
		p, ok := b.take(chat, kindMode, args[1], known)
		if !ok {
			b.reply(ctx, chat, x.fill("confirm_expired"))
			return
		}
		d, err := ml.ChooseMode(ctx, p.name)
		if b.modeDone(ctx, chat, d, err) {
			b.replyKB(ctx, chat, x.fill("mode_set", "{choice}", modeWord(x, p.name)),
				tgapi.Keyboard{{x.button("mode_keep_btn", "/mode keep "+d.ChangeID)}})
		}
	case len(args) == 2 && args[0] == argKeep && botstat.ChangeIDOK(args[1]) && known:
		d, err := ml.KeepMode(ctx, args[1])
		if b.modeDone(ctx, chat, d, err) {
			b.reply(ctx, chat, x.fill("mode_kept"))
		}
	default:
		b.reply(ctx, chat, x.fill("mode_usage"))
	}
}

func (b *Bot) modeStatus(ctx context.Context, chat int64, ml ModeLink) {
	x := b.tx(chat)
	m, err := ml.Mode(ctx)
	if err != nil || !m.Known {
		b.reply(ctx, chat, x.fill("nmbd_unreachable"))
		return
	}
	why := x.detail("why.", m.Reason)
	if m.Reason == "router_missing" && m.WaitS > 0 {
		why = x.detail("why.", m.Reason) + " " + strconv.FormatInt(m.WaitS, 10) + " s"
	}
	var kb tgapi.Keyboard
	for _, c := range botstat.ModeChoices() {
		kb = append(kb, []tgapi.Button{{Text: modeWord(x, c), Data: "/mode " + c}})
	}
	b.replyKB(ctx, chat, x.fill("mode_now", "{mode}", modeWord(x, m.Active), "{choice}", modeWord(x, m.Choice), "{why}", why)+"\n"+x.fill("mode_pick"), kb)
}

// modeDone answers a refusal and reports whether the action was done; logged as codes.
func (b *Bot) modeDone(ctx context.Context, chat int64, d botstat.ModeDone, err error) bool {
	x := b.tx(chat)
	outcome := "done"
	switch {
	case err != nil:
		outcome = "unreachable"
		b.reply(ctx, chat, x.fill("nmbd_unreachable"))
	case !d.Done:
		outcome = codeText(d.Code)
		b.reply(ctx, chat, x.fill("action_refused", "{reason}", x.detail("reason.", d.Code)))
	}
	b.cfg.Log.Emit(bot.LevelInfo, EventMode, bot.Code("outcome", outcome))
	return err == nil && d.Done
}

// modeWord is a mode or choice in words; an unknown code as itself.
func modeWord(x *Texts, code string) string {
	if t, ok := x.t["mode."+code]; ok {
		return t
	}
	return code
}
