//go:build !router

package chat

import (
	"context"

	"nmb/internal/bot/tg"
)

// Package BOTP slice 1: the measuring commands of Python's bot that the native bot lacked.
// /sla explains the report's verdict (the thresholds of internal/report/figures/verdict.go,
// the verdict sentences of the dossier); /dossier is Python's other name of /report (in the
// command table). Package GAPS-4: /diag sends the
// web page's diagnostics Markdown (/api/dev/diagnostics.md: secrets, MAC addresses and personal
// values masked) as a file. Every command answers an owner's private chat only (Judge).

// cmdSLA: what the report's verdict means.
func (b *Bot) cmdSLA(ctx context.Context, chat int64, _ []string, _ bool) {
	b.reply(ctx, chat, b.tx(chat).fill("sla_explain"))
}

// Diagnoser is a link that can fetch the diagnostics Markdown (nmbdctl.Link).
type Diagnoser interface {
	Diagnostics(ctx context.Context) ([]byte, string, error)
}

// LLMer is a link that can fetch a fresh AI summary (nmbdctl.Link, package LLMB).
type LLMer interface {
	LLM(ctx context.Context) ([]byte, string, error)
}

// cmdDiag sends the diagnostics Markdown; arguments are ignored.
func (b *Bot) cmdDiag(ctx context.Context, chat int64, _ []string, _ bool) {
	d, ok := b.cfg.Nmbd.(Diagnoser)
	if !ok {
		b.reply(ctx, chat, b.tx(chat).fill("diag_failed"))
		return
	}
	b.sendMade(ctx, chat, d.Diagnostics)
}

// cmdLLM sends a fresh AI summary (Python's /ai and /llm: the LLM diagnostic bundle with its
// MTR, path MTU, STUN and DNS probes, package LLMB); arguments are ignored.
func (b *Bot) cmdLLM(ctx context.Context, chat int64, _ []string, _ bool) {
	l, ok := b.cfg.Nmbd.(LLMer)
	if !ok {
		b.reply(ctx, chat, b.tx(chat).fill("diag_failed"))
		return
	}
	b.sendMade(ctx, chat, l.LLM)
}

// sendMade fetches one made document and sends it as a file.
func (b *Bot) sendMade(ctx context.Context, chat int64, fetch func(context.Context) ([]byte, string, error)) {
	x := b.tx(chat)
	doc, canSend := b.cfg.Send.(DocumentSender)
	if !canSend {
		b.reply(ctx, chat, x.fill("diag_failed"))
		return
	}
	data, name, err := fetch(ctx)
	if err != nil {
		b.reply(ctx, chat, x.fill("diag_failed"))
		return
	}
	if r := doc.SendDocument(ctx, chat, name, x.fill("diag_caption"), data); r.Outcome != tg.OK {
		b.reply(ctx, chat, x.fill("diag_failed"))
	}
}
