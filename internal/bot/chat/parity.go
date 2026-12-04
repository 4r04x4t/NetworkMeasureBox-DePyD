package chat

import "context"

// Package BOTP slice 1: the measuring commands of Python's bot that the native bot lacked.
// /sla explains the report's verdict (the thresholds of internal/report/figures/verdict.go,
// the verdict sentences of the dossier); /dossier is Python's other name of /report (in the
// command table). The commands whose feature the native build does not have yet answer so
// honestly instead of "unknown command": /ai, /diag and /llm (Python's LLM diagnostic bundle),
// /heal, /audit and /repair (Python's self-repair) and /mode (the network mode lives in
// nmb-netd, which the bot has no link to; the web page sets it). None of them changes anything.

// notYet are the command names of Python's bot answered with not_yet.
var notYet = []string{"ai", "diag", "llm", "heal", "audit", "repair", "mode"}

// cmdSLA: what the report's verdict means.
func (b *Bot) cmdSLA(ctx context.Context, chat int64, _ []string, _ bool) {
	b.reply(ctx, chat, b.tx(chat).fill("sla_explain"))
}

// notYetHandler answers that the command is not in this version; name is the table's name.
func notYetHandler(name string) handler {
	return func(b *Bot, ctx context.Context, chat int64, _ []string, _ bool) {
		b.reply(ctx, chat, b.tx(chat).fill("not_yet", "{cmd}", name))
	}
}
