//go:build !router

package chat

import (
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"nmb/internal/bot/tgapi"
	"nmb/internal/clock"
)

// Verdict is what the access check says of a message (brief S-11 4.4).
type Verdict int

// The verdicts.
const (
	// Ignore: nothing is done and nothing is said (groups, channels, bots, relayed messages).
	Ignore Verdict = iota
	// Stranger: a private chat that is not on the list; it may be told its id.
	Stranger
	// Owner: a private chat of a listed person.
	Owner
)

// Judge is the access check. The listed ids are private chats only (the secret file takes
// positive ids, so no group can be listed): a message is the owner's when it comes from a
// person (no bot, not on behalf of a chat, not through a bot, not forwarded), in a private chat
// whose id is the person's own, and the id is listed.
func Judge(m *tgapi.Message, allowed []int64) Verdict {
	if m == nil || m.From == nil || m.From.IsBot || m.Relayed() || m.Chat.Type != "private" || m.Chat.ID != m.From.ID {
		return Ignore
	}
	if m.Chat.ID <= 0 || !slices.Contains(allowed, m.Chat.ID) {
		return Stranger
	}
	return Owner
}

// The stranger notices: at most one per chat in strangerQuiet, at most strangerKept chats
// remembered (in memory only; never written or logged).
const (
	strangerQuiet = 10 * time.Minute
	strangerKept  = 1000
)

// strangers remembers when each stranger chat was told.
type strangers struct {
	told map[int64]clock.Mono
}

// tell reports whether the chat may be told now, and notes it.
func (s *strangers) tell(chat int64, now clock.Mono) bool {
	if s.told == nil {
		s.told = map[int64]clock.Mono{}
	}
	if at, ok := s.told[chat]; ok && now.Sub(at) < strangerQuiet {
		return false
	}
	if len(s.told) >= strangerKept {
		for id, at := range s.told {
			if now.Sub(at) >= strangerQuiet {
				delete(s.told, id)
			}
		}
		if len(s.told) >= strangerKept {
			return false
		}
	}
	s.told[chat] = now
	return true
}

// Input limits (brief S-11 4.5).
const (
	maxTextRunes = 4096
	maxArgs      = 8
	maxArgBytes  = 256
	maxCmdBytes  = 32
)

// Command is a parsed command: its name (lower case, without "/" and "@bot") and arguments.
type Command struct {
	Name string
	Args []string
}

// Parse reads a message text as a command for the bot named botName. ok is false for a text
// that is no command, names another bot, or breaks a limit.
func Parse(text, botName string) (Command, bool) {
	if !utf8.ValidString(text) || utf8.RuneCountInString(text) > maxTextRunes || !strings.HasPrefix(text, "/") {
		return Command{}, false
	}
	for _, r := range text {
		if r < 0x20 && r != '\n' || r == 0x7f {
			return Command{}, false
		}
	}
	fields := strings.Fields(text)
	head := strings.TrimPrefix(fields[0], "/")
	name, target, named := strings.Cut(head, "@")
	if named && !strings.EqualFold(target, botName) {
		return Command{}, false
	}
	name = strings.ToLower(name)
	if !commandName(name) || len(fields)-1 > maxArgs {
		return Command{}, false
	}
	for _, a := range fields[1:] {
		if len(a) > maxArgBytes {
			return Command{}, false
		}
	}
	return Command{Name: name, Args: fields[1:]}, true
}

// commandName: [a-z][a-z0-9_]{0,31}.
func commandName(s string) bool {
	if len(s) == 0 || len(s) > maxCmdBytes || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// The command budget of one chat: commandBurst at once, one more every commandRefill.
const (
	commandBurst  = 6
	commandRefill = 10 * time.Second
)

// budget is one chat's command budget.
type budget struct {
	tokens   int
	refilled clock.Mono
	warned   bool
}

// take reports whether a command may run now; warn is true once per empty spell, so the
// person is told to wait once.
func (b *budget) take(now clock.Mono) (ok, warn bool) {
	if b.refilled.IsZero() {
		b.tokens, b.refilled = commandBurst, now
	}
	if n := int(now.Sub(b.refilled) / commandRefill); n > 0 {
		b.tokens = min(commandBurst, b.tokens+n)
		b.refilled = b.refilled.Add(time.Duration(n) * commandRefill)
	}
	if b.tokens > 0 {
		b.tokens--
		b.warned = false
		return true, false
	}
	warn = !b.warned
	b.warned = true
	return false, warn
}
