//go:build !router

package chat

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"nmb/internal/bot/nmbdctl"
	"nmb/internal/bot/secret"
	"nmb/internal/bot/tgapi"
	"nmb/internal/donate"
)

// handler answers one command; known says whether the message's age is known.
type handler func(b *Bot, ctx context.Context, chat int64, args []string, known bool)

// commands is the command table: Python's names, with its aliases (brief S-11 4.5).
func commands() map[string]handler {
	help := func(b *Bot, ctx context.Context, chat int64, _ []string, _ bool) {
		x := b.tx(chat)
		b.replyKB(ctx, chat, x.fill("help")+"\n\n\u2764 "+x.fill("donate_title")+": /donate", x.menu())
	}
	table := map[string]handler{
		"start": help, "help": help, "menu": help,
		"status":  (*Bot).cmdStatus,
		"ping":    (*Bot).cmdPing,
		"results": (*Bot).cmdResults, "last": (*Bot).cmdResults,
		"outages": (*Bot).cmdOutages,
		"test":    (*Bot).cmdTest, "speedtest": (*Bot).cmdTest, "speed": (*Bot).cmdTest,
		"vpn": (*Bot).cmdVPN, "wireguard": (*Bot).cmdVPN, "pivpn": (*Bot).cmdVPN,
		"wifi": (*Bot).cmdWifi, "wlan": (*Bot).cmdWifi,
		"adblock": (*Bot).cmdAdblock, "pihole": (*Bot).cmdAdblock, "sinkhole": (*Bot).cmdAdblock,
		"dyndns": (*Bot).cmdDyndns, "duckdns": (*Bot).cmdDyndns,
		"drivers": (*Bot).cmdDrivers, "driver": (*Bot).cmdDrivers,
		"tasks": (*Bot).cmdTasks, "top": (*Bot).cmdTasks, "ps": (*Bot).cmdTasks, "htop": (*Bot).cmdTasks,
		"kill": (*Bot).cmdKill, "backup": (*Bot).cmdBackup, "purge": (*Bot).cmdPurge,
		"mode": (*Bot).cmdMode,
		"lang": (*Bot).cmdLang, "language": (*Bot).cmdLang,
		"report": (*Bot).cmdReport, "dossier": (*Bot).cmdReport,
		"sla":  (*Bot).cmdSLA,
		"diag": (*Bot).cmdDiag, "ai": (*Bot).cmdLLM, "llm": (*Bot).cmdLLM, // packages GAPS-4, LLMB
		"heal": (*Bot).cmdHeal, "audit": (*Bot).cmdAudit, "repair": (*Bot).cmdRepair, // package HEAL
		"donate": (*Bot).cmdDonate, "support": (*Bot).cmdDonate,
		"users": (*Bot).cmdUsers, // package BOT-LIVE
	}
	return table
}

// Commands lists the command names (the tests and the manual's list).
func Commands() []string {
	var names []string
	for n := range commands() {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// cmdDonate: the project's donation addresses (internal/donate), each with a button that copies it.
func (b *Bot) cmdDonate(ctx context.Context, chat int64, _ []string, _ bool) {
	x := b.tx(chat)
	lines := []string{"\u2764 " + x.fill("donate_title"), x.fill("donate_text")}
	var kb tgapi.Keyboard
	for _, a := range donate.Addresses() {
		lines = append(lines, "", a.Network, a.Address)
		kb = append(kb, []tgapi.Button{{Text: x.fill("donate_copy") + ": " + a.Network, Copy: &tgapi.CopyText{Text: a.Address}}})
	}
	b.replyKB(ctx, chat, strings.Join(lines, "\n"), kb)
}

// cmdUsers lists the chats allowed to use the bot, by their last 4 digits only; they are added
// and removed on the web page (package BOT-LIVE). Only a listed chat ever gets here (Judge).
func (b *Bot) cmdUsers(ctx context.Context, chat int64, _ []string, _ bool) {
	tails := make([]string, len(b.cfg.Owners))
	for i, id := range b.cfg.Owners {
		tails[i] = "…" + secret.Tail(id)
	}
	b.reply(ctx, chat, b.tx(chat).fill("users_list", "{n}", strconv.Itoa(len(tails)), "{list}", strings.Join(tails, ", "), "{me}", secret.Tail(chat)))
}

func (b *Bot) dispatch(ctx context.Context, chat int64, cmd Command, known bool) {
	h, ok := commands()[cmd.Name]
	if !ok {
		b.reply(ctx, chat, b.tx(chat).fill("unknown_cmd"))
		return
	}
	h(b, ctx, chat, cmd.Args, known)
}

// cmdStatus: the line, the open or last outage, the runner, the newest result, the clock.
func (b *Bot) cmdStatus(ctx context.Context, chat int64, _ []string, _ bool) {
	x := b.tx(chat)
	snap, ok := b.cfg.Nmbd.Status(ctx)
	if !ok {
		b.reply(ctx, chat, x.fill("nmbd_unreachable"))
		return
	}
	b.SetClockSynced(snap.ClockSynced)
	lines := []string{x.fill("status_head"), x.lineState(snap.Line, snap.Current, snap.ClockSynced)}
	if o := snap.Last; o != nil && o.Ended {
		if snap.ClockSynced {
			lines = append(lines, x.fill("last_outage", "{time}", stamp(o.Start), "{duration}", x.duration(o.Duration)))
		} else {
			lines = append(lines, x.fill("last_outage_notime", "{duration}", x.duration(o.Duration)))
		}
	}
	if snap.SpeedRunning {
		lines = append(lines, x.fill("speed_running"))
	}
	if b.hist.refresh(ctx, b.cfg.Nmbd) == nil {
		if r, ok := b.hist.newest(); ok {
			lines = append(lines, x.fill("last_test", "{result}", x.resultLine(r)))
		}
	}
	if paused, err := b.cfg.Nmbd.Paused(ctx); err == nil {
		for _, p := range paused {
			lines = append(lines, x.fill("engine_paused", "{engine}", p.Engine, "{time}", p.Until.UTC().Format("15:04")))
		}
	}
	if !snap.ClockSynced {
		lines = append(lines, x.fill("clock_unsynced"))
	}
	b.reply(ctx, chat, strings.Join(lines, "\n"))
}

// cmdResults: the newest finished row of each engine, engines in name order.
func (b *Bot) cmdResults(ctx context.Context, chat int64, _ []string, _ bool) {
	x := b.tx(chat)
	if err := b.hist.refresh(ctx, b.cfg.Nmbd); err != nil {
		b.reply(ctx, chat, x.fill("nmbd_unreachable"))
		return
	}
	rows := b.hist.perEngine()
	if len(rows) == 0 {
		b.reply(ctx, chat, x.fill("results_none"))
		return
	}
	lines := []string{x.fill("results_head")}
	for _, r := range rows {
		lines = append(lines, x.resultLine(r))
	}
	b.reply(ctx, chat, strings.Join(lines, "\n"))
}

// outagesShown is how many ended outages /outages lists.
const outagesShown = 5

// cmdOutages: the open outage and the last ended ones, newest first.
func (b *Bot) cmdOutages(ctx context.Context, chat int64, _ []string, _ bool) {
	x := b.tx(chat)
	rows, open, err := b.cfg.Nmbd.Outages(ctx)
	if err != nil {
		b.reply(ctx, chat, x.fill("nmbd_unreachable"))
		return
	}
	if len(rows) == 0 && open == nil {
		b.reply(ctx, chat, x.fill("outages_none"))
		return
	}
	lines := []string{x.fill("outages_head")}
	if open != nil {
		lines = append(lines, x.fill("outage_open", "{time}", x.outageStart(*open), "{cause}", x.detail("cause.", open.Cause)))
	}
	for i := len(rows) - 1; i >= 0 && i >= len(rows)-outagesShown; i-- {
		r := rows[i]
		lines = append(lines, x.fill("outage_line", "{time}", x.outageStart(r),
			"{duration}", x.duration(time.Duration(r.DurationMs)*time.Millisecond), "{cause}", x.detail("cause.", r.Cause)))
	}
	b.reply(ctx, chat, strings.Join(lines, "\n"))
}

// cmdTest asks nmbd for a run of the named engine ("all", or none: the box's automated engine)
// and follows the job; one bot job at a time. A message of unknown age does not start a run
// (fail closed; brief S-11 4.6). nmbd says whether the engine is on the box.
func (b *Bot) cmdTest(ctx context.Context, chat int64, args []string, known bool) {
	x := b.tx(chat)
	engine := ""
	if len(args) == 1 {
		engine = strings.ToLower(args[0])
	}
	switch {
	case len(args) > 1 || (len(args) == 1 && !engineWord(engine)):
		b.reply(ctx, chat, x.fill("test_args"))
		return
	case !known:
		b.reply(ctx, chat, x.fill("age_unknown"))
		return
	}
	b.mu.Lock()
	running := b.job != 0
	b.mu.Unlock()
	if running {
		b.reply(ctx, chat, x.fill("test_running"))
		return
	}
	st, err := b.cfg.Nmbd.Run(ctx, engine)
	var refused *nmbdctl.Refused
	switch {
	case errors.As(err, &refused):
		b.reply(ctx, chat, x.fill("test_refused", "{reason}", x.detail("reason.", refused.Reason)))
		return
	case err != nil:
		b.reply(ctx, chat, x.fill("nmbd_unreachable"))
		return
	}
	job := strconv.FormatInt(st.JobID, 10)
	key := "test_started"
	if st.Queued {
		key = "test_queued"
	}
	b.mu.Lock()
	b.job = st.JobID
	b.mu.Unlock()
	b.reply(ctx, chat, x.fill(key, "{job}", job))
	b.follow.Add(1)
	go b.followJob(ctx, chat, st.JobID)
}

// followJob asks for the job until it is done and sends its rows.
func (b *Bot) followJob(ctx context.Context, chat, id int64) {
	defer b.follow.Done()
	defer func() {
		b.mu.Lock()
		b.job = 0
		b.mu.Unlock()
	}()
	x, job := b.tx(chat), strconv.FormatInt(id, 10)
	silent := 0
	for waited := time.Duration(0); waited < jobWaitMost && silent < jobSilentMost; waited += jobPoll {
		if b.cfg.Clock.Sleep(ctx, jobPoll) != nil {
			return
		}
		v, err := b.cfg.Nmbd.Job(ctx, id)
		if err != nil {
			silent++
			continue
		}
		silent = 0
		if v.State == nmbdctl.JobDone {
			b.remember(v.Rows)
			b.reply(ctx, chat, x.jobText(v, job))
			return
		}
	}
	b.reply(ctx, chat, x.fill("test_lost", "{job}", job))
}

// jobText is the answer for a finished job: its rows, or that it ended without one.
func (x *Texts) jobText(v nmbdctl.Job, job string) string {
	if len(v.Rows) == 0 {
		return x.fill("test_ended", "{job}", job, "{reason}", x.detail("reason.", v.Reason))
	}
	lines := []string{x.fill("test_done", "{job}", job)}
	for _, r := range v.Rows {
		lines = append(lines, x.rowLine(r.Engine, r.Status, r.ReasonCode, r.DownBps, r.UpBps, nil, "")+serverText(r.ServerName, r.ServerLoc))
	}
	return strings.Join(lines, "\n")
}

// lineState is the line's state in words.
func (x *Texts) lineState(line string, open *watchOutage, synced bool) string {
	switch line {
	case "down":
		if open != nil && synced {
			return x.fill("line_down", "{time}", stamp(open.Start))
		}
		return x.fill("line_down_notime")
	case "up":
		return x.fill("line_up")
	}
	return x.fill("line_unknown")
}

// resultLine is one stored row in words.
func (x *Texts) resultLine(r nmbdctl.SpeedRow) string {
	at := x.at(time.UnixMilli(r.TS), r.TS > 0)
	return x.rowLine(r.Engine, r.Status, "", r.DownBps, r.UpBps, r.PingUs, at) + serverText(r.ServerName, r.ServerLoc)
}

// serverText is the server of a result as a second line, " · " between name and location, ""
// when neither is known (package SRVLOC). The texts are the box's cleaned columns; the bot sends
// plain text, so nothing is interpreted.
func serverText(name, location string) string {
	var parts []string
	for _, p := range []string{name, location} {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "\n  " + strings.Join(parts, " · ")
}

// rowLine is one result: the rates and the ping, each "--" when not measured, or that it did
// not complete and why.
func (x *Texts) rowLine(engine, status, reason string, down, up, pingUs *int64, at string) string {
	if engine == "" {
		engine = Unknown
	}
	if status != statusOK {
		return x.fill("result_failed", "{engine}", engine, "{reason}", x.detail("reason.", reason), "{time}", at)
	}
	return x.fill("result_ok", "{engine}", engine, "{down}", mbit(down), "{up}", mbit(up), "{ping}", millis(pingUs), "{time}", at)
}

// outageStart is an outage's start time, or "--" when the clock was not synchronised then.
func (x *Texts) outageStart(r nmbdctl.OutageRow) string {
	if !r.TimeKnown() || r.StartTS <= 0 {
		return Unknown
	}
	return stamp(time.UnixMilli(r.StartTS))
}

// statusOK and statusError are the row status codes of a finished test.
const (
	statusOK    = "ok"
	statusError = "error"
)

// languageOf is a Telegram language_code as one of the bot's languages ("pt-BR" is pt_br);
// English when the bot has none of it.
func languageOf(code string) string {
	code = strings.ToLower(strings.ReplaceAll(code, "-", "_"))
	if slices.Contains(secret.Languages(), code) {
		return code
	}
	if base, _, ok := strings.Cut(code, "_"); ok && slices.Contains(secret.Languages(), base) {
		return base
	}
	return secret.DefaultLanguage
}

// formatID writes a chat id.
func formatID(id int64) string { return strconv.FormatInt(id, 10) }

// engineWord: an engine's name as the runner writes them ([a-z0-9_], 1 to 16).
func engineWord(s string) bool {
	if len(s) == 0 || len(s) > 16 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// cmdPing: each probe target's latest minute, from nmbd's status record (Python's /ping
// answered from the last 60 s of samples).
func (b *Bot) cmdPing(ctx context.Context, chat int64, _ []string, _ bool) {
	x := b.tx(chat)
	rows, ok := b.cfg.Nmbd.Ping(ctx)
	if !ok {
		b.reply(ctx, chat, x.fill("nmbd_unreachable"))
		return
	}
	if len(rows) == 0 {
		b.replyKB(ctx, chat, x.fill("ping_none"), x.pingKeys())
		return
	}
	lines := []string{x.fill("ping_head")}
	for _, r := range rows {
		addr := r.Addr.String()
		switch {
		case !r.Measured:
			lines = append(lines, x.fill("ping_line_nominute", "{addr}", addr))
		case r.AvgUs == nil:
			lines = append(lines, x.fill("ping_line_noanswer", "{addr}", addr, "{loss}", percent(r.Lost, r.Sent)))
		default:
			lines = append(lines, x.fill("ping_line", "{addr}", addr, "{avg}", millis(r.AvgUs), "{loss}", percent(r.Lost, r.Sent)))
		}
	}
	b.replyKB(ctx, chat, strings.Join(lines, "\n"), x.pingKeys())
}

// percent is part of whole in whole percent.
func percent(part, whole int64) string {
	if whole <= 0 {
		return Unknown
	}
	return strconv.FormatInt((part*100+whole/2)/whole, 10)
}

// cmdLang: without an argument the language buttons; with one, the chat's language is set
// (kept on the box; package S-11h) and the menu follows in it.
func (b *Bot) cmdLang(ctx context.Context, chat int64, args []string, _ bool) {
	x := b.tx(chat)
	if len(args) == 0 || b.cfg.Languages == nil {
		b.replyKB(ctx, chat, x.fill("lang_pick"), langKeys())
		return
	}
	lang := strings.ToLower(strings.ReplaceAll(args[0], "-", "_"))
	if len(args) > 1 || !slices.Contains(secret.Languages(), lang) {
		b.replyKB(ctx, chat, x.fill("lang_bad"), langKeys())
		return
	}
	if err := b.cfg.Languages.Set(chat, lang); err != nil {
		b.reply(ctx, chat, x.fill("lang_failed"))
		return
	}
	x = b.tx(chat)
	b.replyKB(ctx, chat, x.fill("lang_set", "{lang}", languageName(lang)), x.menu())
}
