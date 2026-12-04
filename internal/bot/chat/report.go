//go:build !router

package chat

import (
	"context"
	"strings"

	"nmb/internal/bot/tg"
)

// The /report command (package R-03b): the SLA dossier of the last 24 hours, 7 days or 31 days
// in the chat's language, made by nmbd from its stored measurements and sent as an HTML file.

// Reporter is a link that can fetch the dossier (nmbdctl.Link).
type Reporter interface {
	Report(ctx context.Context, window, lang string) ([]byte, string, error)
}

// DocumentSender is a sender that can send a file (the paced Telegram client).
type DocumentSender interface {
	SendDocument(ctx context.Context, chatID int64, name, caption string, data []byte) tg.Result
}

// reportWindows are the windows /report takes; the first is the default.
var reportWindows = []string{"24h", "7d", "31d"}

func (b *Bot) cmdReport(ctx context.Context, chat int64, args []string, _ bool) {
	x := b.tx(chat)
	window := reportWindows[0]
	if len(args) == 1 {
		window = strings.ToLower(args[0])
	}
	ok := len(args) <= 1
	if ok {
		ok = false
		for _, w := range reportWindows {
			ok = ok || w == window
		}
	}
	if !ok {
		b.reply(ctx, chat, x.fill("report_args"))
		return
	}
	rep, canReport := b.cfg.Nmbd.(Reporter)
	doc, canSend := b.cfg.Send.(DocumentSender)
	if !canReport || !canSend {
		b.reply(ctx, chat, x.fill("report_failed"))
		return
	}
	b.reply(ctx, chat, x.fill("report_making"))
	data, name, err := rep.Report(ctx, window, x.lang)
	if err != nil {
		b.reply(ctx, chat, x.fill("report_failed"))
		return
	}
	if r := doc.SendDocument(ctx, chat, name, x.fill("report_caption", "{window}", window), data); r.Outcome != tg.OK {
		b.reply(ctx, chat, x.fill("report_failed"))
	}
}

// DailyReport sends every chat in chats the dossier of the previous calendar day (nmbd's window
// "day", package B11) in its language, made once per language. date names the day in the
// caption. False: no dossier could be made or sent to any chat (asked again later).
func (b *Bot) DailyReport(ctx context.Context, chats []int64, date string) bool {
	rep, canReport := b.cfg.Nmbd.(Reporter)
	doc, canSend := b.cfg.Send.(DocumentSender)
	if !canReport || !canSend {
		return false
	}
	type made struct {
		data []byte
		name string
		ok   bool
	}
	byLang := map[string]made{}
	sent := false
	for _, chat := range chats {
		x := b.tx(chat)
		m, have := byLang[x.lang]
		if !have {
			data, name, err := rep.Report(ctx, "day", x.lang)
			m = made{data, name, err == nil}
			byLang[x.lang] = m
		}
		if !m.ok {
			continue
		}
		if r := doc.SendDocument(ctx, chat, m.name, x.fill("report_daily_caption", "{date}", date), m.data); r.Outcome == tg.OK {
			sent = true
		}
	}
	return sent
}
