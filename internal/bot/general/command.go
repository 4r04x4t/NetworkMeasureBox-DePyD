//go:build !router

package general

import (
	"context"
	"fmt"
	"io"
	"slices"
	"sort"
	"time"

	"nmb/internal/bot/msg"
	"nmb/internal/bot/secret"
	"nmb/internal/bot/tg"
	"nmb/internal/bot/tgapi"
	"nmb/internal/clock"
)

// The general build's one-shot verbs (package BOT-WEB): "nmb-bot --pair" and "nmb-bot --check"
// as root, for the web page's root helper (nmb-botact-apply) or the owner. Their output is the
// router build's (internal/bot Pair and Check), so one parser reads both.

// CommandAPI is the part of Telegram's API the verbs use; tgapi.Client is the real one.
type CommandAPI interface {
	GetUpdates(ctx context.Context, offset int64, wait time.Duration) (tgapi.Batch, tg.Result)
	SendMessage(ctx context.Context, chatID int64, text string) tg.Result
	Close()
}

// Command is what the verbs are given.
type Command struct {
	Secret func() (secret.Settings, secret.Reason) // root's secret file
	Lock   func() error                            // the seccomp filter, before any network
	API    func(secret.Token) CommandAPI
	Clock  clock.Clock
	Stdout io.Writer
	Stderr io.Writer
}

// commandBound bounds one verb's calls to Telegram.
const commandBound = 30 * time.Second

// pairMaxAge bounds the age --pair prints; an older or later date is printed without one.
const pairMaxAge = 24 * time.Hour

func (c Command) open(verb string, needChats bool) (CommandAPI, secret.Settings, bool) {
	set, why := c.Secret()
	if why == "" && needChats {
		why = set.Usable()
	}
	if why == "" && c.Lock() != nil {
		why = "no_seccomp_filter"
	}
	if why != "" {
		set.Token.Wipe()
		_, _ = fmt.Fprintf(c.Stderr, "nmb-bot: %s refused: %s\n", verb, why)
		return nil, secret.Settings{}, false
	}
	return c.API(set.Token), set, true
}

// Pair asks Telegram once for the messages that wait, without confirming any, and prints for
// each person who wrote to the bot in a private chat "id <n>[ seen <s> s ago][ (listed)]",
// nothing else of any update. It stores nothing.
func Pair(c Command) int {
	api, set, ok := c.open("pair", false)
	if !ok {
		return 1
	}
	defer api.Close()
	defer set.Token.Wipe()
	ctx, cancel := c.Clock.WithTimeout(context.Background(), commandBound)
	defer cancel()
	batch, res := api.GetUpdates(ctx, 0, 0)
	if res.Outcome != tg.OK {
		_, _ = fmt.Fprintf(c.Stderr, "nmb-bot: pair refused: %s\n", res.Outcome)
		return 1
	}
	seen := PrivateSenders(batch.Updates)
	ids := make([]int64, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	now := c.Clock.Wall().Unix()
	for _, id := range ids {
		line := fmt.Sprintf("id %d", id)
		if age := now - seen[id]; age >= 0 && age <= int64(pairMaxAge/time.Second) {
			line += fmt.Sprintf(" seen %d s ago", age)
		}
		if slices.Contains(set.ChatIDs, id) {
			line += " (listed)"
		}
		_, _ = fmt.Fprintln(c.Stdout, line)
	}
	if len(ids) == 0 {
		_, _ = fmt.Fprintln(c.Stdout, "no private message waits: write to the bot from the phone, then run --pair again")
	}
	return 0
}

// PrivateSenders are the people who wrote to the bot in their own private chat, each with the
// date of the newest message: a person, not a bot, not relayed, and the chat is the person's own.
func PrivateSenders(updates []tgapi.Update) map[int64]int64 {
	seen := map[int64]int64{}
	for _, u := range updates {
		m := u.Message
		if m == nil || m.From == nil || m.From.IsBot || m.From.ID <= 0 || m.Relayed() {
			continue
		}
		if m.Chat.Type == "private" && m.From.ID == m.Chat.ID && m.Date >= seen[m.From.ID] {
			seen[m.From.ID] = m.Date
		}
	}
	return seen
}

// Check sends the fixed test text to each listed chat and prints "sent <n> of <m>"; a request
// that failed is named by its code on stderr. 0 when every chat took it.
func Check(c Command) int {
	api, set, ok := c.open("check", true)
	if !ok {
		return 1
	}
	defer api.Close()
	defer set.Token.Wipe()
	texts, err := msg.Load(set.Language, set.Name)
	if err != nil {
		_, _ = fmt.Fprintln(c.Stderr, "nmb-bot: check refused: bad_language")
		return 1
	}
	sent := 0
	for _, chat := range set.ChatIDs {
		ctx, cancel := c.Clock.WithTimeout(context.Background(), commandBound)
		res := api.SendMessage(ctx, chat, texts.Check())
		cancel()
		if res.Outcome == tg.OK {
			sent++
			continue
		}
		_, _ = fmt.Fprintf(c.Stderr, "nmb-bot: check: %s\n", res.Outcome)
		if res.Outcome != tg.ChatRefused {
			break // the token, the line or Telegram: the next chat would fail the same way
		}
	}
	_, _ = fmt.Fprintf(c.Stdout, "sent %d of %d\n", sent, len(set.ChatIDs))
	if sent != len(set.ChatIDs) {
		return 1
	}
	return 0
}
