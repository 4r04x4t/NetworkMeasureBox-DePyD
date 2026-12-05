//go:build !router

package general

import (
	"context"
	"sync"
	"time"

	"nmb/internal/bot"
	"nmb/internal/bot/tg"
	"nmb/internal/bot/tgapi"
	"nmb/internal/clock"
)

// Pace is the bot's own sending ceiling (brief S-11 4.1 point 8): at most one message per
// second in one chat and at most PerSecond over all chats. A 429 with retry_after waits that
// long and sends the same message once more. Every message of the alert engine and of the
// commands goes through one Paced sender.
type Pace struct {
	ChatGap   time.Duration
	PerSecond int
}

// DefaultPace is the product's ceiling (below the Bots FAQ's figures).
func DefaultPace() Pace { return Pace{ChatGap: time.Second, PerSecond: 25} }

// chatsKept bounds the chats whose last send is remembered.
const chatsKept = 1024

// Paced is the paced sender around the client.
type Paced struct {
	api   API
	clk   clock.Clock
	pace  Pace
	log   *bot.Logger
	mu    sync.Mutex
	last  map[int64]clock.Mono
	slots []clock.Mono // the sends of the last second, oldest first
}

// NewPaced wraps api.
func NewPaced(api API, clk clock.Clock, pace Pace, log *bot.Logger) *Paced {
	return &Paced{api: api, clk: clk, pace: pace, log: log, last: map[int64]clock.Mono{}}
}

// Connected and Close are the client's.
func (p *Paced) Connected() bool { return p.api.Connected() }

// Close is the client's.
func (p *Paced) Close() { p.api.Close() }

// SendMessage waits for the chat's and the overall slot, sends, and after a 429 waits the
// named time (bounded by the client) and sends once more.
func (p *Paced) SendMessage(ctx context.Context, chat int64, text string) tg.Result {
	return p.SendKeyboard(ctx, chat, text, nil)
}

// SendKeyboard is SendMessage with an inline keyboard.
func (p *Paced) SendKeyboard(ctx context.Context, chat int64, text string, kb tgapi.Keyboard) tg.Result {
	if err := p.wait(ctx, chat); err != nil {
		return tg.Result{Outcome: tg.Offline}
	}
	r := p.api.SendKeyboard(ctx, chat, text, kb)
	if r.Outcome == tg.RateLimited && r.RetryAfter > 0 {
		if p.clk.Sleep(ctx, r.RetryAfter) != nil {
			return r
		}
		if err := p.wait(ctx, chat); err != nil {
			return tg.Result{Outcome: tg.Offline}
		}
		r = p.api.SendKeyboard(ctx, chat, text, kb)
	}
	p.log.Emit(levelOf(r.Outcome), bot.EventSent, bot.Code("outcome", string(r.Outcome)))
	return r
}

// AnswerCallback is the client's: it sends no message, so it takes no slot.
func (p *Paced) AnswerCallback(ctx context.Context, id string) tg.Result {
	return p.api.AnswerCallback(ctx, id)
}

// wait blocks until the chat's gap and the overall rate allow a send, then takes the slot.
func (p *Paced) wait(ctx context.Context, chat int64) error {
	for {
		d := p.take(chat)
		if d <= 0 {
			return nil
		}
		if err := p.clk.Sleep(ctx, d); err != nil {
			return err
		}
	}
}

// take takes the slot and returns 0, or returns how long to wait.
func (p *Paced) take(chat int64) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.clk.Mono()
	if at, ok := p.last[chat]; ok {
		if d := p.pace.ChatGap - now.Sub(at); d > 0 {
			return d
		}
	}
	for len(p.slots) > 0 && now.Sub(p.slots[0]) >= time.Second {
		p.slots = p.slots[1:]
	}
	if p.pace.PerSecond > 0 && len(p.slots) >= p.pace.PerSecond {
		return time.Second - now.Sub(p.slots[0])
	}
	if len(p.last) >= chatsKept {
		for id, at := range p.last {
			if now.Sub(at) >= p.pace.ChatGap {
				delete(p.last, id)
			}
		}
	}
	p.last[chat] = now
	p.slots = append(p.slots, now)
	return 0
}

func levelOf(o tg.Outcome) string {
	if o == tg.OK {
		return bot.LevelInfo
	}
	return bot.LevelWarn
}

// documentAPI is a client that also sends documents (tgapi.Client).
type documentAPI interface {
	SendDocument(ctx context.Context, chatID int64, name, caption string, data []byte) tg.Result
}

// SendDocument waits for the slots like a message and sends one document (the bot's /report);
// a client without documents answers BadAnswer.
func (p *Paced) SendDocument(ctx context.Context, chat int64, name, caption string, data []byte) tg.Result {
	d, ok := p.api.(documentAPI)
	if !ok {
		return tg.Result{Outcome: tg.BadAnswer}
	}
	if err := p.wait(ctx, chat); err != nil {
		return tg.Result{Outcome: tg.Offline}
	}
	r := d.SendDocument(ctx, chat, name, caption, data)
	p.log.Emit(levelOf(r.Outcome), bot.EventSent, bot.Code("outcome", string(r.Outcome)))
	return r
}
