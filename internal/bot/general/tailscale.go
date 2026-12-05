//go:build !router

package general

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"nmb/internal/bot"
	"nmb/internal/bot/chat"
	"nmb/internal/clock"
	"nmb/internal/tailscale"
)

// /tailscale of the general bot (package TS-INSTALL, owner 2026-12-04): for a box with no
// display, the owner sees Tailscale's state and, while tailscaled waits for a login, the login
// link. Only the owner's private chat (chat.Judge), only a fresh message (chat.MaxAge), at most
// one answer per tsQuiet; anything else goes on to the chat package as before (where an
// unknown command is answered as such). The bot only reads the LocalAPI: no change is made.

// EventTailscale is the log event of an answered /tailscale (the state only, never the link).
const EventTailscale = "bot_tailscale"

const (
	tsCommand = "tailscale"
	tsAlias   = "mesh" // Python's other name (package BOTP)
	tsQuiet   = 5 * time.Second
	tsAsk     = 5 * time.Second
)

// TSRead reads tailscaled's state with the login link (tailscale.Client.Read).
type TSRead func(ctx context.Context, now time.Time) (tailscale.Status, error)

// SystemTSRead is the reader of the system tailscaled's socket, its calls bounded by clk.
func SystemTSRead(clk clock.Clock) TSRead {
	c := tailscale.New(tailscale.Socket, clk)
	return func(ctx context.Context, now time.Time) (tailscale.Status, error) { return c.Read(ctx, now, true) }
}

// tsCmd answers /tailscale.
type tsCmd struct {
	d    Deps
	send *Paced
	mu   sync.Mutex
	last map[int64]time.Duration
	base clock.Mono
}

func newTSCmd(d Deps, send *Paced) *tsCmd {
	return &tsCmd{d: d, send: send, last: map[int64]time.Duration{}, base: d.Clock.Mono()}
}

// handle answers j when it is an owner's /tailscale and reports whether it took it.
func (t *tsCmd) handle(ctx context.Context, j job) bool {
	m := j.u.Message
	if t == nil || t.d.Tailscale == nil || j.u.Callback != nil || m == nil {
		return false
	}
	if chat.Judge(m, t.d.Settings.ChatIDs) != chat.Owner || !isTSCommand(m.Text) {
		return false
	}
	ref := j.date
	if ref.IsZero() {
		ref = t.d.Clock.Wall()
	}
	if m.Date > 0 && ref.Sub(time.Unix(m.Date, 0)) > chat.MaxAge {
		t.d.Log.Emit(bot.LevelInfo, chat.EventStale)
		return true
	}
	if !t.may(m.Chat.ID) {
		return true
	}
	lang := t.langOf(m.Chat.ID)
	ask, cancel := t.d.Clock.WithTimeout(ctx, tsAsk)
	st, err := t.d.Tailscale(ask, t.d.Clock.Wall())
	cancel()
	text := tsAnswer(qualityTextsOf(lang), st, err)
	t.d.Log.Emit(bot.LevelInfo, EventTailscale, bot.Code("state", tsState(st, err)))
	t.send.SendMessage(ctx, m.Chat.ID, text)
	return true
}

// isTSCommand: the text is /tailscale or its alias (a bot name allowed) in the command form.
func isTSCommand(text string) bool {
	name, _, _ := strings.Cut(strings.TrimPrefix(strings.Fields(text + " x")[0], "/"), "@")
	if !strings.HasPrefix(text, "/") || (!strings.EqualFold(name, tsCommand) && !strings.EqualFold(name, tsAlias)) {
		return false
	}
	_, ok := chat.Parse(text, botNameOf(text))
	return ok
}

// langOf is the chat's own language, else the bot's.
func (t *tsCmd) langOf(chatID int64) string {
	if t.d.Languages != nil {
		if l, ok := t.d.Languages.Get(chatID); ok {
			return l
		}
	}
	return t.d.Settings.Language
}

// may: at most one answer per chat in tsQuiet (the clock's monotonic time).
func (t *tsCmd) may(chatID int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.d.Clock.Mono().Sub(t.base)
	if last, ok := t.last[chatID]; ok && now-last < tsQuiet {
		return false
	}
	if len(t.last) > 64 {
		clear(t.last)
	}
	t.last[chatID] = now
	return true
}

// botNameOf is the "@name" of a command text, so that chat.Parse checks only the shape.
func botNameOf(text string) string {
	head := strings.Fields(text + " x")[0]
	_, name, _ := strings.Cut(head, "@")
	return name
}

func tsState(st tailscale.Status, err error) string {
	switch {
	case err == nil:
		return st.State
	case errors.Is(err, tailscale.ErrNotRunning):
		return tailscale.StateNotRunning
	}
	return tailscale.StateError
}

// tsAnswer is the reply: the state, the address and name when there, the login link while a
// login is needed.
func tsAnswer(tx map[string]string, st tailscale.Status, err error) string {
	get := func(k string) string { return tx[k] }
	switch state := tsState(st, err); state {
	case tailscale.StateNotRunning:
		return get("ts_not_running")
	case tailscale.StateError:
		return get("ts_error")
	case tailscale.StateNeedsLogin:
		if st.LoginURL != nil {
			return strings.ReplaceAll(get("ts_login"), "{url}", *st.LoginURL)
		}
		return get("ts_needs_login")
	default:
		lines := []string{strings.ReplaceAll(get("ts_state"), "{state}", state)}
		if st.IPv4 != nil {
			lines = append(lines, "IPv4: "+*st.IPv4)
		}
		if st.DNSName != nil {
			lines = append(lines, "MagicDNS: "+*st.DNSName)
		}
		return strings.Join(lines, "\n")
	}
}
