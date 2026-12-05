package bot

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"sort"
	"time"

	"nmb/internal/bot/msg"
	"nmb/internal/bot/secret"
	"nmb/internal/bot/tg"
	"nmb/internal/bot/watch"
	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
)

// Exit codes of the commands (docs/cli/nmb-bot.md).
const (
	ExitFailure = 1
)

// Reasons of the bot_start_failed line and of the commands' stderr line.
const (
	ReasonNotLocked = "not_locked"
	ReasonRoots     = "roots_refused"
	ReasonTexts     = "no_texts"
	ReasonDeps      = "bad_deps"
)

// Start is everything the bot's commands take from the machine, in the order they use it
// (brief D3, 5.3; B-R13). The profile of cmd/nmb-bot hands the real ones; the tests hand
// recorders.
//
// The order is the security of the start: Conf, Secret and RootsFile read root-owned files
// with fixed paths and nothing else; Lock then gives up root for good and installs the seccomp
// filter; only after Lock returned nil is Network asked for the dial function, and only the
// loop behind it opens a socket (nmbd's control socket, the connection to Telegram).
type Start struct {
	Stdout io.Writer
	Stderr io.Writer
	Clock  clock.Clock
	Pid    int
	// Conf reads nmb.conf's switch (as root).
	Conf func() speedconf.Settings
	// Secret reads the secret file (as root).
	Secret func() (secret.Settings, secret.Reason)
	// RootsFile reads the optional roots file's bytes (as root); nil when there is none.
	RootsFile func() ([]byte, secret.Reason)
	// Lock drops the privileges and installs the filter; its error's text is a code.
	Lock func() error
	// Network makes the dial function from the roots file's bytes (nil: the built-in roots).
	// It is called after Lock only.
	Network func(roots []byte) (tg.DialFunc, error)
	// Status asks nmbd for its record.
	Status func(ctx context.Context) (watch.Snapshot, bool)
	// Stop gets the stop signals.
	Stop <-chan os.Signal
	// FreeMemory gives memory back to the system (debug.FreeOSMemory).
	FreeMemory func()
}

// logger is the start's logger on stdout.
func (s Start) logger() *Logger { return NewLogger(s.Stdout, s.Clock, s.Pid) }

// Daemon is "nmb-bot --daemon" (brief 5.3). Without "[telegram] enabled = true" it opens
// nothing, writes nothing and returns ExitOK (B-R24). With the switch on and no usable secret
// file it writes one bot_refused_no_secret line with the reason code and returns ExitOK, so
// that procd does not start it again and again (B-R23). Token and chat ids in nmb.conf are
// named in one warning and never read (B-R03).
func Daemon(s Start) int {
	conf := s.Conf()
	if !conf.Telegram.Enabled {
		return ExitOK
	}
	log := s.logger()
	if conf.Telegram.SecretKeys {
		log.Emit(LevelWarn, EventInConf)
	}
	set, why := s.Secret()
	if why == "" {
		why = set.Usable()
	}
	if why != "" {
		set.Token.Wipe()
		log.Emit(LevelWarn, EventRefused, Code("reason", string(why)))
		return ExitOK
	}
	client, texts, reason := s.locked(set)
	if reason != "" {
		set.Token.Wipe()
		log.Emit(LevelErr, EventStartFail, Code("reason", reason))
		return ExitFailure
	}
	return Run(Config{Clock: s.Clock, Status: s.Status, Sender: client, Texts: texts, Chats: set.ChatIDs,
		NotifySpeed: set.NotifySpeed, Log: log, FreeMemory: s.FreeMemory}, s.Stop)
}

// locked reads the roots file, locks the process down and only then makes the client. The
// reason is a code; "" when the client is made.
func (s Start) locked(set secret.Settings) (*tg.Client, *msg.Texts, string) {
	if s.Lock == nil || s.Network == nil || s.Clock == nil {
		return nil, nil, ReasonDeps
	}
	var roots []byte
	if s.RootsFile != nil {
		data, why := s.RootsFile()
		switch why {
		case "":
			roots = data
		case secret.ReasonMissing: // no file: the built-in roots
		default:
			return nil, nil, ReasonRoots
		}
	}
	if err := s.Lock(); err != nil {
		return nil, nil, ReasonNotLocked
	}
	dial, err := s.Network(roots)
	if err != nil || dial == nil {
		return nil, nil, ReasonRoots
	}
	texts, err := msg.Load(set.Language, set.Name)
	if err != nil {
		return nil, nil, ReasonTexts
	}
	return tg.New(s.Clock, dial, set.Token), texts, ""
}

// Guard wraps a dial function so that a connection is made only while check passes: the
// profile's check asks the proof of the privilege drop and of the seccomp filter (B-R13). A
// refused check is offline, and dial is not called.
func Guard(check func() error, dial func(ctx context.Context) (net.Conn, tg.Outcome)) tg.DialFunc {
	return func(ctx context.Context) (net.Conn, tg.Outcome) {
		if check == nil || check() != nil {
			return nil, tg.Offline
		}
		return dial(ctx)
	}
}

// refuse writes the one stderr line of a refused command.
func (s Start) refuse(command, reason string) int {
	_, _ = fmt.Fprintf(s.Stderr, "nmb-bot: %s: refused: %s\n", command, reason)
	return ExitFailure
}

// commandClient is the client of --check and --pair: the stored secret, the lock, the dial.
func (s Start) commandClient(command string, needChats bool) (*tg.Client, *msg.Texts, secret.Settings, bool) {
	set, why := s.Secret()
	if why == "" && needChats {
		why = set.Usable()
	}
	if why != "" {
		set.Token.Wipe()
		s.refuse(command, string(why))
		return nil, nil, secret.Settings{}, false
	}
	client, texts, reason := s.locked(set)
	if reason != "" {
		set.Token.Wipe()
		s.refuse(command, reason)
		return nil, nil, secret.Settings{}, false
	}
	return client, texts, set, true
}

// Check is "nmb-bot --check" (B-R26): it sends the fixed test text to each listed id and
// prints "sent <n> of <m>"; a request that failed is named by its code on stderr. ExitOK when
// every chat took it.
func Check(s Start) int {
	client, texts, set, ok := s.commandClient("check", true)
	if !ok {
		return ExitFailure
	}
	defer client.Close()
	defer set.Token.Wipe()
	sent := 0
	for _, chat := range set.ChatIDs {
		res := client.SendMessage(context.Background(), chat, texts.Check())
		if res.Outcome == tg.OK {
			sent++
			continue
		}
		_, _ = fmt.Fprintf(s.Stderr, "nmb-bot: check: %s\n", res.Outcome)
		if res.Outcome != tg.ChatRefused {
			break // the token, the line or Telegram: the next chat would fail the same way
		}
	}
	_, _ = fmt.Fprintf(s.Stdout, "sent %d of %d\n", sent, len(set.ChatIDs))
	if sent != len(set.ChatIDs) {
		return ExitFailure
	}
	return ExitOK
}

// pairMaxAge bounds the age that --pair prints; an older or later date is printed without one.
const pairMaxAge = 24 * time.Hour

// Pair is "nmb-bot --pair" (B-R25): with the stored token it asks Telegram once for the
// messages that wait, without confirming any, and prints for each person who wrote to the bot
// in a private chat "id <number> seen <n> s ago", and nothing else of any update: no text, no
// name. It stores nothing; the owner puts the id into the secret file with --set-secret.
func Pair(s Start) int {
	client, _, set, ok := s.commandClient("pair", false)
	if !ok {
		return ExitFailure
	}
	defer client.Close()
	defer set.Token.Wipe()
	updates, res := client.GetUpdates(context.Background())
	if res.Outcome != tg.OK {
		return s.refuse("pair", string(res.Outcome))
	}
	seen := privateSenders(updates)
	ids := make([]int64, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	now := s.Clock.Wall().Unix()
	for _, id := range ids {
		line := fmt.Sprintf("id %d", id)
		if age := now - seen[id]; age >= 0 && age <= int64(pairMaxAge/time.Second) {
			line += fmt.Sprintf(" seen %d s ago", age)
		}
		if slices.Contains(set.ChatIDs, id) {
			line += " (listed)"
		}
		_, _ = fmt.Fprintln(s.Stdout, line)
	}
	if len(ids) == 0 {
		_, _ = fmt.Fprintln(s.Stdout, "no private message waits: write to the bot from the phone, then run --pair again")
	}
	return ExitOK
}

// privateSenders are the people who wrote to the bot in their own private chat, each with the
// date of the newest message: a person, not a bot, and the chat is the person's own.
func privateSenders(updates []tg.Update) map[int64]int64 {
	seen := map[int64]int64{}
	for _, u := range updates {
		person := u.Message && u.HasFrom && !u.FromIsBot && u.FromID > 0
		if person && u.ChatType == "private" && u.FromID == u.ChatID && u.Date >= seen[u.FromID] {
			seen[u.FromID] = u.Date
		}
	}
	return seen
}

// SecretPlace is where the secret file is and who must own it.
type SecretPlace struct {
	Path  string
	Owner secret.Owner
}

// SetSecret is "nmb-bot --set-secret" (B-R03): the file's lines from standard input (never an
// argument, never a terminal), checked, written 0600. It prints "bot-secret: set" and never a
// byte of the input.
func SetSecret(in io.Reader, terminal bool, place SecretPlace, stdout, stderr io.Writer) int {
	data, why := secret.ReadInput(in, terminal)
	if why == "" {
		why = secret.Write(place.Path, data, place.Owner)
	}
	clear(data)
	if why != "" {
		_, _ = fmt.Fprintf(stderr, "nmb-bot: set-secret: refused: %s\n", why)
		return ExitFailure
	}
	_, _ = io.WriteString(stdout, "bot-secret: set\nthe bot reads it at its next start: /etc/init.d/nmb-bot restart\n")
	return ExitOK
}

// ClearSecret is "nmb-bot --clear-secret": the file is removed.
func ClearSecret(place SecretPlace, stdout, stderr io.Writer) int {
	if why := secret.Remove(place.Path); why != "" {
		_, _ = fmt.Fprintf(stderr, "nmb-bot: clear-secret: refused: %s\n", why)
		return ExitFailure
	}
	_, _ = io.WriteString(stdout, "bot-secret: cleared\n")
	return ExitOK
}
