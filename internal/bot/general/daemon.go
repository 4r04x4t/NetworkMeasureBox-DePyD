//go:build !router

// Package general is the daemon of the general build's Telegram bot (package S-11g): the
// nmb-bot.service process on x86-64 and ARM, with its own user and no root. It runs three
// parts side by side until a stop signal:
//
//   - the alert engine of the router bot (internal/bot: nmbd's status record every 15 s,
//     outage start and end, a finished speed test per notify_speed), unchanged;
//   - the command side (internal/bot/chat): a long poll of getUpdates, one worker that answers
//     the owner's commands from nmbd's interfaces;
//   - the daily summary to every listed chat, once a day at the summary hour (nmb.conf
//     [telegram] summary_hour, default 8) local time, while nmbd says the clock is
//     synchronised.
//
// A result of a test started from a chat is told by the command side only: the alert engine
// does not see it (speedGate).
//
// Every message goes through one Paced sender. The token is in the client only.
package general

import (
	"context"
	"maps"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"

	"nmb/internal/bot"
	"nmb/internal/bot/chat"
	"nmb/internal/bot/msg"
	"nmb/internal/bot/secret"
	"nmb/internal/bot/tg"
	"nmb/internal/bot/tgapi"
	"nmb/internal/bot/watch"
	"nmb/internal/botstat"
	"nmb/internal/clock"
)

// API is the Telegram client as the daemon uses it (tgapi.Client).
type API interface {
	GetMe(ctx context.Context) (tgapi.Me, tg.Result)
	GetUpdates(ctx context.Context, offset int64, wait time.Duration) (tgapi.Batch, tg.Result)
	SendMessage(ctx context.Context, chatID int64, text string) tg.Result
	SendKeyboard(ctx context.Context, chatID int64, text string, kb tgapi.Keyboard) tg.Result
	AnswerCallback(ctx context.Context, id string) tg.Result
	Connected() bool
	Close()
}

// The daemon's times (brief S-11 4.1 point 7, 4.2).
const (
	// PollWait is getUpdates' long-poll timeout.
	PollWait = 30 * time.Second
	// The back-off after a failed poll: 2 s, times 1.5, at most 60 s; after 401 one hour; after
	// 409 one minute.
	backoffFirst     = 2 * time.Second
	backoffMax       = 60 * time.Second
	unauthorizedWait = time.Hour
	conflictWait     = time.Minute
	// workQueue bounds the updates waiting for the worker; more are dropped and counted.
	workQueue = 32
	// DefaultSummaryHour is the local hour of the daily summary when nmb.conf sets none.
	DefaultSummaryHour = 8
	// summaryCheck is how often the summary's time is looked at.
	summaryCheck = time.Minute
)

// Log events of the daemon (codes and counts only).
const (
	EventPoll    = "bot_poll"
	EventBusy    = "bot_busy_dropped"
	EventSummary = "bot_summary"
	// EventSummaryHour: the summary hour read at the start and where it came from.
	EventSummaryHour = "bot_summary_hour"
)

// Deps is everything the daemon uses.
type Deps struct {
	Clock    clock.Clock
	API      API
	Nmbd     chat.Nmbd
	Settings secret.Settings
	Log      *bot.Logger
	Stop     <-chan os.Signal
	// Pace is the sending ceiling (DefaultPace in the product).
	Pace Pace
	// Location is the local zone of the daily summary (time.Local in the product).
	Location *time.Location
	// Details asks nmbd's status record as its raw details (nmbdlink.AskDetails); nil: no loss
	// and latency alerts. Quality is their settings (DefaultQuality with ApplyQuality).
	Details func(ctx context.Context) ([]byte, bool)
	Quality Quality
	// FreeMemory is handed to the alert engine.
	FreeMemory func()
	// SummaryHour is the local hour of the daily summary (0..23; ReadSummaryHour).
	SummaryHour int
	// DailyReport: send the previous day's SLA dossier at 00:05 local time (ReadDailyReport;
	// package B11).
	DailyReport bool
	// BotSettings asks nmbd for the bot's settings set from the web page or the CLI (package
	// BOTCONF; nmbdctl.Link.BotSettings); nil: not watched. Started are those applied at the
	// start: when nmbd's differ, Run ends with ExitSettingsChanged and systemd starts it again.
	BotSettings func(ctx context.Context) (map[string]string, error)
	Started     map[string]string
	// Languages keeps the chats' own languages (LangFile; nil: none).
	Languages chat.Languages
	// VPN is nmb-wg's link and Photos the client's photo calls (/vpn; nil: none).
	VPN    chat.VPN
	Photos chat.Photos
	// Tailscale reads tailscaled for /tailscale (SystemTSRead; nil: the command is not there).
	Tailscale TSRead
	// Health and Services read host health and systemd unit states from nmbd (nil: disabled).
	Health   func(ctx context.Context) (botstat.Health, error)
	Services func(ctx context.Context) (botstat.Services, error)
}

// Run runs the daemon until a stop signal and returns the exit code. The settings must be
// usable (secret.Settings.Usable).
func Run(d Deps) int {
	alertTexts, err := msg.Load(d.Settings.Language, d.Settings.Name)
	if err != nil {
		d.Log.Emit(bot.LevelErr, bot.EventStartFail, bot.Code("reason", "no_texts"))
		return 1
	}
	texts, err := chat.LoadTexts(d.Settings.Language, d.Settings.Name)
	if err != nil {
		d.Log.Emit(bot.LevelErr, bot.EventStartFail, bot.Code("reason", "no_texts"))
		return 1
	}
	send := NewPaced(d.API, d.Clock, d.Pace, d.Log)
	cb := chat.New(chat.Config{Clock: d.Clock, Nmbd: d.Nmbd, Send: send, Texts: texts, Name: d.Settings.Name,
		Owners: d.Settings.ChatIDs, Log: d.Log, Languages: d.Languages,
		VPN: d.VPN, Photos: d.Photos})
	ctx, cancel := context.WithCancel(context.Background())
	alertStop := make(chan os.Signal, 1)
	var wg sync.WaitGroup
	code := 0
	wg.Add(1)
	go func() {
		defer wg.Done()
		status := func(ctx context.Context) (watch.Snapshot, bool) {
			s, ok := d.Nmbd.Status(ctx)
			cb.SetClockSynced(ok && s.ClockSynced)
			return s, ok
		}
		code = bot.Run(bot.Config{Clock: d.Clock, Status: status, Sender: send, Texts: alertTexts, Chats: d.Settings.ChatIDs,
			NotifySpeed: d.Settings.NotifySpeed, Log: d.Log, FreeMemory: d.FreeMemory}, alertStop)
		cancel() // a panic of the engine ends the daemon
	}()
	changed := startLoops(ctx, &wg, d, cb, send)
	select {
	case <-d.Stop:
	case <-ctx.Done():
	case <-changed:
		code = ExitSettingsChanged
	}
	alertStop <- os.Interrupt
	cancel()
	d.API.Close()
	wg.Wait()
	cb.Wait()
	return code
}

// startLoops starts the chat, report and settings loops in wg; the channel is signalled
// when the bot's settings changed in nmbd.
func startLoops(ctx context.Context, wg *sync.WaitGroup, d Deps, cb *chat.Bot, send *Paced) <-chan struct{} {
	work := make(chan job, workQueue)
	wg.Add(5)
	go func() { defer wg.Done(); qualityLoop(ctx, d, send) }()
	go func() { defer wg.Done(); goneLoop(ctx, d, send) }() // OOKLA-FAILOVER
	go func() { defer wg.Done(); poll(ctx, d, cb, work) }()
	go func() { defer wg.Done(); worker(ctx, cb, newTSCmd(d, send), work) }()
	go func() { defer wg.Done(); summaries(ctx, d, cb, send) }()
	if d.DailyReport {
		wg.Add(1)
		go func() { defer wg.Done(); dailyReports(ctx, d, cb) }()
	}
	changed := make(chan struct{})
	if d.BotSettings != nil {
		wg.Add(1)
		go func() { defer wg.Done(); watchSettings(ctx, d, changed) }()
	}
	return changed
}

// ExitSettingsChanged ends the bot when its settings changed in nmbd: a failure to systemd
// (Restart=on-failure), which starts it again with them (package BOTCONF).
const ExitSettingsChanged = 3

// EventSettingsChanged means the settings nmbd keeps for the bot changed; the bot restarts.
const EventSettingsChanged = "bot_settings_changed"

// watchSettings asks nmbd for the bot's settings every summaryCheck and closes changed once
// they differ from those applied at the start. An unreachable nmbd changes nothing.
func watchSettings(ctx context.Context, d Deps, changed chan<- struct{}) {
	t := d.Clock.NewTicker(summaryCheck)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
		}
		now, err := d.BotSettings(ctx)
		if err != nil || maps.Equal(now, d.Started) || len(now) == 0 && len(d.Started) == 0 {
			continue
		}
		d.Log.Emit(bot.LevelInfo, EventSettingsChanged, bot.Count("keys", int64(len(now))))
		close(changed)
		return
	}
}

// job is one update with its answer's Date header.
type job struct {
	u     tgapi.Update
	date  time.Time
	fresh bool
}

// poll asks getMe until it works, then polls getUpdates. The offset is set past a batch before
// the batch is handled, so a slow command never delays the next poll and nothing is handled
// twice.
func poll(ctx context.Context, d Deps, cb *chat.Bot, work chan<- job) {
	var back time.Duration
	fresh := false // the first answer may hold presses of long ago
	for ctx.Err() == nil {
		me, r := d.API.GetMe(ctx)
		if r.Outcome == tg.OK {
			cb.SetName(me.Username)
			break
		}
		back = pause(ctx, d, r, back)
	}
	offset, back := int64(0), time.Duration(0)
	for ctx.Err() == nil {
		b, r := d.API.GetUpdates(ctx, offset, PollWait)
		if r.Outcome != tg.OK {
			fresh = false
			back = pause(ctx, d, r, back)
			continue
		}
		back = 0
		for _, u := range b.Updates {
			offset = max(offset, u.ID+1)
		}
		for _, u := range b.Updates {
			select {
			case work <- job{u: u, date: b.Date, fresh: fresh}:
			default:
				d.Log.Emit(bot.LevelWarn, EventBusy)
			}
		}
		fresh = true
	}
}

// pause waits after a failed call and returns the back-off step that was used.
func pause(ctx context.Context, d Deps, r tg.Result, back time.Duration) time.Duration {
	if ctx.Err() != nil {
		return back
	}
	d.Log.Emit(bot.LevelWarn, EventPoll, bot.Code("outcome", string(r.Outcome)))
	wait := nextBackoff(back)
	back = wait
	switch r.Outcome {
	case tg.Unauthorized:
		wait = unauthorizedWait
	case tgapi.Conflict:
		wait = conflictWait
	case tg.RateLimited:
		if r.RetryAfter > 0 {
			wait = r.RetryAfter
		}
	}
	_ = d.Clock.Sleep(ctx, wait)
	return back
}

// nextBackoff is the next step: 2 s, then times 1.5, at most 60 s.
func nextBackoff(back time.Duration) time.Duration {
	if back <= 0 {
		return backoffFirst
	}
	return min(back*3/2, backoffMax)
}

// worker answers the updates one after another.
func worker(ctx context.Context, cb *chat.Bot, ts *tsCmd, work <-chan job) {
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-work:
			if ts.handle(ctx, j) {
				continue
			}
			cb.Handle(ctx, j.u, j.date, j.fresh)
		}
	}
}

// summaries sends the daily summary once a day at d.SummaryHour local time, only while nmbd says
// the clock is synchronised (a time from an unset clock is no day). A start after the hour
// does not send that day's summary.
func summaries(ctx context.Context, d Deps, cb *chat.Bot, send *Paced) {
	loc := d.Location
	if loc == nil {
		loc = time.UTC
	}
	hour := d.SummaryHour
	if hour < 0 || hour > 23 {
		hour = DefaultSummaryHour
	}
	day := startDay(d.Clock.Wall().In(loc), hour)
	t := d.Clock.NewTicker(summaryCheck)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
		}
		now := d.Clock.Wall()
		local := now.In(loc)
		if !due(local, hour, day, cb.ClockSynced()) {
			continue
		}
		digest, ok := cb.Summary(ctx, now)
		if !ok {
			continue // asked again at the next check
		}
		day = dayOf(local)
		d.Log.Emit(bot.LevelInfo, EventSummary, bot.Count("chats", int64(len(d.Settings.ChatIDs))))
		for _, id := range d.Settings.ChatIDs {
			send.SendMessage(ctx, id, cb.SummaryText(digest, id))
		}
	}
}

// The daily report (package B11; brief R-03 4.15): at 00:05 local time, the previous calendar
// day, while nmbd says the clock is synchronised; a failed day is tried again every
// reportRetry until reportGiveUp local time. A start after 00:05 does not send that day's.
const (
	reportMinute = 5
	reportRetry  = 15 * time.Minute
	reportGiveUp = 6 // hour
	// EventDailyReport: the day's dossier was sent (or given up).
	EventDailyReport = "bot_daily_report"
)

func dailyReports(ctx context.Context, d Deps, cb *chat.Bot) {
	loc := d.Location
	if loc == nil {
		loc = time.UTC
	}
	done := reportStartDone(d.Clock.Wall().In(loc))
	var next time.Time
	t := d.Clock.NewTicker(summaryCheck)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
		}
		now := d.Clock.Wall()
		local := now.In(loc)
		today := dayOf(local)
		act := reportAction(local, done)
		if act == reportWait || now.Before(next) || !cb.ClockSynced() {
			continue
		}
		if act == reportLate {
			done = today
			d.Log.Emit(bot.LevelWarn, EventDailyReport, bot.Code("result", "given_up"))
			continue
		}
		y := local.AddDate(0, 0, -1)
		if cb.DailyReport(ctx, d.Settings.ChatIDs, dayOf(y)) {
			done = today
			d.Log.Emit(bot.LevelInfo, EventDailyReport, bot.Count("chats", int64(len(d.Settings.ChatIDs))))
			continue
		}
		next = now.Add(reportRetry)
	}
}

// reportStartDone is the day counted as sent at a start at local: today's once 00:05 has passed.
func reportStartDone(local time.Time) string {
	if local.Hour() > 0 || local.Minute() >= reportMinute {
		return dayOf(local)
	}
	return ""
}

// What the daily report loop does at local time with the day done sent.
const (
	reportWait = iota // not yet 00:05, or today's is sent
	reportSend        // send (or try again)
	reportLate        // past reportGiveUp: today's is given up
)

func reportAction(local time.Time, done string) int {
	switch {
	case dayOf(local) == done || local.Hour() == 0 && local.Minute() < reportMinute:
		return reportWait
	case local.Hour() >= reportGiveUp:
		return reportLate
	}
	return reportSend
}

func dayOf(t time.Time) string { return t.Format(time.DateOnly) }

// startDay is the day whose summary counts as sent at a start at local: today's once the hour
// has passed (a start after the hour does not send that day's), else none.
func startDay(local time.Time, hour int) string {
	if local.Hour() < hour {
		return ""
	}
	return dayOf(local)
}

// due: the summary is to be sent now: the clock is synchronised, the hour has come, and the
// day's summary was not sent.
func due(local time.Time, hour int, sent string, synced bool) bool {
	return synced && local.Hour() >= hour && dayOf(local) != sent
}

// ownResults is what the gate asks of the command side.
type ownResults interface {
	TestActive() bool
	OwnResult(status string, down, up *int64) bool
}

// speedGate keeps the results of tests started from a chat from the alert engine (the command
// side tells them, with the job's rows). While such a test waits or runs, the engine sees the
// last result it saw; afterwards a result that matches a row of that test is not shown either,
// and the engine keeps seeing the one before. Any other new result passes.
type speedGate struct {
	own   ownResults
	shown *watch.SpeedResult
	held  []string // the keys of results kept back, so that they stay kept back
}

// maxHeld bounds the keys kept.
const maxHeld = 16

func (g *speedGate) filter(s *watch.Snapshot) {
	r := s.Speed
	switch {
	case g.own.TestActive():
		s.Speed = g.shown
		return
	case r == nil:
	case slices.Contains(g.held, resultKey(r)):
		s.Speed = g.shown
		return
	case g.own.OwnResult(r.Status, r.Down, r.Up):
		g.held = append(g.held, resultKey(r))
		if len(g.held) > maxHeld {
			g.held = slices.Clone(g.held[len(g.held)-maxHeld:])
		}
		s.Speed = g.shown
		return
	}
	g.shown = r
}

// resultKey names a result by all its members.
func resultKey(r *watch.SpeedResult) string {
	num := func(p *int64) string {
		if p == nil {
			return "-"
		}
		return strconv.FormatInt(*p, 10)
	}
	return num(r.Seq) + " " + num(r.TS) + " " + r.Status + " " + r.Reason + " " + num(r.Down) + " " + num(r.Up)
}
