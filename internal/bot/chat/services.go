//go:build !router

package chat

import (
	"context"
	"strconv"
	"strings"
	"time"

	"nmb/internal/bot"
	"nmb/internal/bot/tgapi"
	"nmb/internal/botstat"
)

// Package BOTP slice 3: Python's owner commands over the box's processes, narrowed to NMB's own
// services. /tasks, /top and /ps show the NMB services' state, memory and CPU time; /kill
// restarts one service of the maintenance helper's fixed list (never a pid); /backup lists the
// stored backups and stores a new one; /purge N deletes measured rows older than N days. Every
// change waits for the owner's confirmation tap; nmbd checks the unit and the days again and
// audits the action.

// ServiceLink is a link that can ask for the service verbs (nmbdctl.Link).
type ServiceLink interface {
	Services(ctx context.Context) (botstat.Services, error)
	Restart(ctx context.Context, unit string) (botstat.Done, error)
	Backups(ctx context.Context) (botstat.Backups, error)
	SaveBackup(ctx context.Context) (botstat.Done, error)
	Purge(ctx context.Context, days int) (botstat.Done, error)
}

// P3ActionLink is the optional mutating action set implemented by nmbdctl.Link.
type P3ActionLink interface {
	Reboot(ctx context.Context) (botstat.Done, error)
	AdblockAct(ctx context.Context, action string) (botstat.Done, error)
	DyndnsAct(ctx context.Context, action string) (botstat.Done, error)
	VPNAct(ctx context.Context, action string) (botstat.Done, error)
	BackupExport(ctx context.Context) (botstat.BackupExport, error)
}

// Kinds of the held actions and the log event of an action and its outcome (codes only).
const (
	kindRestart  = "restart"
	kindReboot   = "reboot"
	kindBackup   = "backup"
	kindPurge    = "purge"
	kindAdblock  = "adblock"
	kindDyndns   = "dyndns"
	kindVPNAct   = "vpn_act"
	EventService = "bot_service_action"
	argGo        = "go"
)

func (b *Bot) p3Actions(ctx context.Context, chat int64, f func(P3ActionLink)) {
	pl, ok := b.cfg.Nmbd.(P3ActionLink)
	if !ok {
		b.reply(ctx, chat, b.tx(chat).fill("nmbd_unreachable"))
		return
	}
	f(pl)
}

// services runs f on the link when it has the service verbs, else says nmbd cannot be reached.
func (b *Bot) services(ctx context.Context, chat int64, f func(ServiceLink)) {
	sl, ok := b.cfg.Nmbd.(ServiceLink)
	if !ok {
		b.reply(ctx, chat, b.tx(chat).fill("nmbd_unreachable"))
		return
	}
	f(sl)
}

// cmdTasks: each NMB service's state, memory and CPU time.
func (b *Bot) cmdTasks(ctx context.Context, chat int64, _ []string, _ bool) {
	x := b.tx(chat)
	b.services(ctx, chat, func(sl ServiceLink) {
		s, err := sl.Services(ctx)
		switch {
		case err != nil:
			b.reply(ctx, chat, x.fill("nmbd_unreachable"))
			return
		case !s.Known:
			b.reply(ctx, chat, x.fill("tasks_unknown"))
			return
		}
		lines := []string{x.fill("tasks_head")}
		for _, u := range s.Units {
			state := x.word(u.Active)
			if !u.Loaded {
				state = x.fill("tasks_not_installed")
			}
			lines = append(lines, x.fill("tasks_line", "{unit}", u.Unit, "{state}", state, "{mem}", mib(u.MemBytes), "{cpu}", cpuSeconds(u.CPUNs)))
		}
		if s.Checked > 0 {
			lines = append(lines, x.fill("tasks_checked", "{time}", stamp(time.Unix(s.Checked, 0))))
		}
		b.reply(ctx, chat, strings.Join(lines, "\n"))
	})
}

// mib is bytes in MiB with one decimal, "--" when not counted.
func mib(v *uint64) string {
	if v == nil {
		return Unknown
	}
	return strconv.FormatFloat(float64(*v)/(1<<20), 'f', 1, 64)
}

// cpuSeconds is nanoseconds in whole seconds, "--" when not counted.
func cpuSeconds(v *uint64) string {
	if v == nil {
		return Unknown
	}
	return strconv.FormatUint(*v/1e9, 10)
}

// unitOf is the fixed list's unit a word names ("nmb-wg" or "nmb-wg.service"); false: none.
func unitOf(w string) (string, bool) {
	for _, u := range botstat.Restartable() {
		if w == u || w+".service" == u {
			return u, true
		}
	}
	return "", false
}

// cmdKill: without a word the units as buttons; /kill UNIT asks to confirm; /kill go TOKEN is
// the tap. A pid or a unit off the list is refused here and again in nmbd.
func (b *Bot) cmdKill(ctx context.Context, chat int64, args []string, known bool) {
	x := b.tx(chat)
	switch {
	case len(args) == 0:
		var kb tgapi.Keyboard
		for _, u := range botstat.Restartable() {
			kb = append(kb, []tgapi.Button{{Text: u, Data: "/kill " + u}})
		}
		b.replyKB(ctx, chat, x.fill("kill_pick"), kb)
	case len(args) == 2 && args[0] == argGo:
		p, ok := b.take(chat, kindRestart, args[1], known)
		if !ok {
			b.reply(ctx, chat, x.fill("confirm_expired"))
			return
		}
		b.services(ctx, chat, func(sl ServiceLink) {
			d, err := sl.Restart(ctx, p.name)
			b.done(ctx, chat, kindRestart, d, err, x.fill("kill_done", "{unit}", p.name))
		})
	case len(args) == 1:
		u, ok := unitOf(args[0])
		if !ok {
			b.reply(ctx, chat, x.fill("kill_not_allowed"))
			return
		}
		b.confirm(ctx, chat, kindRestart, u, known, x.fill("kill_confirm", "{unit}", u), "/kill go ")
	default:
		b.reply(ctx, chat, x.fill("kill_not_allowed"))
	}
}

// cmdBackup: the stored backups and a button to store one now; /backup go TOKEN is the tap.
func (b *Bot) cmdBackup(ctx context.Context, chat int64, args []string, known bool) {
	x := b.tx(chat)
	if len(args) == 2 && args[0] == argGo {
		if _, ok := b.take(chat, kindBackup, args[1], known); !ok {
			b.reply(ctx, chat, x.fill("confirm_expired"))
			return
		}
		b.services(ctx, chat, func(sl ServiceLink) {
			d, err := sl.SaveBackup(ctx)
			b.done(ctx, chat, kindBackup, d, err, x.fill("backup_saved", "{slot}", strconv.Itoa(d.Slot)))
		})
		return
	}
	if len(args) == 1 && args[0] == "send" {
		b.sendBackupDoc(ctx, chat)
		return
	}
	if len(args) != 0 {
		b.reply(ctx, chat, x.fill("backup_usage"))
		return
	}
	b.services(ctx, chat, func(sl ServiceLink) {
		l, err := sl.Backups(ctx)
		if err != nil {
			b.reply(ctx, chat, x.fill("nmbd_unreachable"))
			return
		}
		lines := []string{x.fill("backup_head", "{n}", strconv.Itoa(len(l.Stored)), "{max}", strconv.Itoa(l.Max))}
		for _, s := range l.Stored {
			lines = append(lines, x.fill("backup_line", "{slot}", strconv.Itoa(s.Slot), "{time}", stamp(time.Unix(s.Made, 0)),
				"{kb}", strconv.Itoa((s.Bytes+1023)/1024)))
		}
		b.confirm(ctx, chat, kindBackup, "", known, strings.Join(lines, "\n")+"\n\n"+x.fill("backup_confirm"), "/backup go ")
	})
}

func (b *Bot) sendBackupDoc(ctx context.Context, chat int64) {
	x := b.tx(chat)
	doc, canSend := b.cfg.Send.(DocumentSender)
	if !canSend {
		b.reply(ctx, chat, x.fill("nmbd_unreachable"))
		return
	}
	b.p3Actions(ctx, chat, func(pl P3ActionLink) {
		ex, err := pl.BackupExport(ctx)
		if err != nil || len(ex.Data) == 0 {
			b.reply(ctx, chat, x.fill("nmbd_unreachable"))
			return
		}
		if r := doc.SendDocument(ctx, chat, ex.Name, x.fill("backup_sent_caption"), ex.Data); r.Outcome != "ok" {
			b.reply(ctx, chat, x.fill("diag_failed"))
		}
	})
}

// cmdReboot: /reboot or /reboot now asks for confirmation; /reboot go TOKEN triggers sys.reboot.
func (b *Bot) cmdReboot(ctx context.Context, chat int64, args []string, known bool) {
	x := b.tx(chat)
	if len(args) == 2 && args[0] == argGo {
		if _, ok := b.take(chat, kindReboot, args[1], known); !ok {
			b.reply(ctx, chat, x.fill("confirm_expired"))
			return
		}
		b.p3Actions(ctx, chat, func(pl P3ActionLink) {
			d, err := pl.Reboot(ctx)
			b.done(ctx, chat, kindReboot, d, err, x.fill("reboot_done"))
		})
		return
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "now") {
		b.confirm(ctx, chat, kindReboot, "", known, x.fill("reboot_confirm"), "/reboot go ")
		return
	}
	b.reply(ctx, chat, x.fill("reboot_usage"))
}

// cmdPurge: /purge N asks to confirm the deletion of the measured rows older than N days;
// /purge go TOKEN is the tap.
func (b *Bot) cmdPurge(ctx context.Context, chat int64, args []string, known bool) {
	x := b.tx(chat)
	if len(args) == 2 && args[0] == argGo {
		p, ok := b.take(chat, kindPurge, args[1], known)
		if !ok {
			b.reply(ctx, chat, x.fill("confirm_expired"))
			return
		}
		days, _ := strconv.Atoi(p.name)
		b.services(ctx, chat, func(sl ServiceLink) {
			d, err := sl.Purge(ctx, days)
			b.done(ctx, chat, kindPurge, d, err, x.fill("purge_done", "{rows}", strconv.FormatInt(d.Rows, 10), "{days}", p.name))
		})
		return
	}
	days, err := strconv.Atoi(strings.Join(args, " "))
	if len(args) != 1 || err != nil || !botstat.PurgeDaysOK(days) {
		b.reply(ctx, chat, x.fill("purge_usage", "{max}", strconv.Itoa(botstat.PurgeMaxDays)))
		return
	}
	n := strconv.Itoa(days)
	b.confirm(ctx, chat, kindPurge, n, known, x.fill("purge_confirm", "{days}", n), "/purge go ")
}

// confirm holds the action and sends text with its confirmation button (data: cmd + token).
// A message of unknown age holds nothing (fail closed).
func (b *Bot) confirm(ctx context.Context, chat int64, kind, name string, known bool, text, cmd string) {
	x := b.tx(chat)
	if !known {
		b.reply(ctx, chat, x.fill("action_age_unknown"))
		return
	}
	token, ok := b.hold(chat, kind, name)
	if !ok {
		b.reply(ctx, chat, x.fill("slow_down"))
		return
	}
	b.replyKB(ctx, chat, text, tgapi.Keyboard{{x.button("confirm_btn", cmd+token)}})
}

// done answers an action's outcome: ok on success, else the refusal in words; logged as codes.
func (b *Bot) done(ctx context.Context, chat int64, kind string, d botstat.Done, err error, ok string) {
	x := b.tx(chat)
	outcome := "done"
	switch {
	case err != nil:
		outcome = "unreachable"
		b.reply(ctx, chat, x.fill("nmbd_unreachable"))
	case !d.Done:
		outcome = codeText(d.Code)
		b.reply(ctx, chat, x.fill("action_refused", "{reason}", x.detail("reason.", d.Code)))
	default:
		b.reply(ctx, chat, ok)
	}
	b.cfg.Log.Emit(bot.LevelInfo, EventService, bot.Code("action", kind), bot.Code("outcome", outcome))
}
