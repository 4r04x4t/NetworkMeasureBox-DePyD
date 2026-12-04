//go:build !router

package chat

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"nmb/internal/bot/nmbdctl"
	"nmb/internal/botstat"
)

// Package HEAL slice 3: Python's /heal, /audit and /repair over the maintenance helper's
// self-heal (internal/botstat heal.go). /heal shows the summary; /audit asks for a new audit;
// /repair NAME restarts an NMB service of the helper's fixed list or puts a broken settings
// file back from its good copy. nmbd and the helper check the name against their own lists.

// Healer is a link that can read and ask the self-heal (nmbdctl.Link).
type Healer interface {
	Heal(ctx context.Context) (botstat.Heal, error)
	HealRequest(ctx context.Context, a botstat.HealArgs) (botstat.HealAnswer, error)
}

// maxSteps is the number of heal steps /heal shows.
const maxSteps = 5

func (b *Bot) healer(ctx context.Context, chat int64) (Healer, bool) {
	h, ok := b.cfg.Nmbd.(Healer)
	if !ok {
		b.reply(ctx, chat, b.tx(chat).fill("nmbd_unreachable"))
	}
	return h, ok
}

func (b *Bot) cmdHeal(ctx context.Context, chat int64, _ []string, _ bool) {
	h, ok := b.healer(ctx, chat)
	if !ok {
		return
	}
	v, err := h.Heal(ctx)
	if err != nil {
		b.reply(ctx, chat, b.tx(chat).fill("nmbd_unreachable"))
		return
	}
	b.reply(ctx, chat, healText(b.tx(chat), v))
}

func (b *Bot) cmdAudit(ctx context.Context, chat int64, _ []string, _ bool) {
	b.healAsk(ctx, chat, botstat.HealArgs{Action: botstat.HealAudit})
}

func (b *Bot) cmdRepair(ctx context.Context, chat int64, args []string, _ bool) {
	x := b.tx(chat)
	if len(args) != 1 {
		h, ok := b.healer(ctx, chat)
		if !ok {
			return
		}
		v, err := h.Heal(ctx)
		if err != nil {
			b.reply(ctx, chat, x.fill("nmbd_unreachable"))
			return
		}
		b.reply(ctx, chat, x.fill("heal_repair_usage", "{list}", candidates(x, v)))
		return
	}
	b.healAsk(ctx, chat, repairArgs(args[0]))
}

// repairArgs: a settings file (.conf) is restored; any other name is a unit (".service" added
// when it has no suffix). The lists are nmbd's and the helper's to hold.
func repairArgs(name string) botstat.HealArgs {
	name = strings.ToLower(name)
	if strings.HasSuffix(name, ".conf") {
		return botstat.HealArgs{Action: botstat.HealRestore, Target: name}
	}
	if !strings.Contains(name, ".") {
		name += ".service"
	}
	return botstat.HealArgs{Action: botstat.HealRestart, Target: name}
}

func (b *Bot) healAsk(ctx context.Context, chat int64, a botstat.HealArgs) {
	x := b.tx(chat)
	if !a.Valid() {
		b.reply(ctx, chat, x.fill("heal_refused"))
		return
	}
	h, ok := b.healer(ctx, chat)
	if !ok {
		return
	}
	if _, err := h.HealRequest(ctx, a); err != nil {
		var refused *nmbdctl.Refused
		if errors.As(err, &refused) || errors.Is(err, nmbdctl.ErrBadAnswer) {
			b.reply(ctx, chat, x.fill("heal_refused"))
			return
		}
		b.reply(ctx, chat, x.fill("nmbd_unreachable"))
		return
	}
	b.reply(ctx, chat, x.fill("heal_sent", "{action}", a.Action+" "+a.Target))
}

// candidates are the failed units and the broken files; "none" when there is nothing.
func candidates(x *Texts, v botstat.Heal) string {
	list := append([]string{}, v.Failed...)
	for _, f := range v.Files {
		if f.State == "broken" {
			list = append(list, f.File)
		}
	}
	if len(list) == 0 {
		return x.fill("heal_none")
	}
	return strings.Join(list, ", ")
}

// healText is /heal's answer.
func healText(x *Texts, v botstat.Heal) string {
	if v.Helper == "missing" {
		return x.fill("heal_helper_missing")
	}
	at := Unknown
	if v.Checked > 0 {
		at = stamp(time.Unix(v.Checked, 0))
	}
	lines := []string{x.fill("heal_head", "{state}", x.word(v.Helper), "{time}", at)}
	failed := x.fill("heal_none")
	if len(v.Failed) > 0 {
		failed = strings.Join(v.Failed, ", ")
	}
	lines = append(lines, x.fill("heal_units", "{n}", strconv.Itoa(v.Units), "{failed}", failed))
	for _, f := range v.Files {
		lines = append(lines, x.fill("heal_file", "{file}", f.File, "{state}", x.word(f.State)))
	}
	if v.AutoOn {
		lines = append(lines, x.fill("heal_auto_on", "{n}", strconv.Itoa(v.AutoN), "{m}", strconv.Itoa(v.AutoMin)))
	} else {
		lines = append(lines, x.fill("heal_auto_off"))
	}
	if v.Rollback != "" && v.Rollback != "none" {
		lines = append(lines, x.fill("heal_rollback", "{state}", x.word(v.Rollback)))
	}
	if len(v.Steps) > 0 {
		lines = append(lines, x.fill("heal_steps"))
	}
	for _, s := range v.Steps[max(0, len(v.Steps)-maxSteps):] {
		lines = append(lines, x.fill("heal_step", "{time}", stamp(time.Unix(s.At, 0)), "{tier}", strconv.Itoa(s.Tier),
			"{action}", strings.TrimSpace(s.Action+" "+s.Target), "{result}", x.word(s.Result)))
	}
	return strings.Join(lines, "\n")
}
