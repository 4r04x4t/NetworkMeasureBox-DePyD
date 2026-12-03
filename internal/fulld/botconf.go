package fulld

import (
	"bytes"
	"context"
	"slices"
	"sort"
	"strings"

	"nmb/internal/config/schema"
	"nmb/internal/ipc"
	"nmb/internal/routerd"
	"nmb/internal/statefile"
	"nmb/internal/web/api/config"
)

// The bot's settings (package BOTCONF; orchestrator 2026-12-03): the telegram.* keys nmb-bot
// applies at its start, set from the web page or nmbd --config-set, are kept in one small file of
// the daemon's state folder (the daemon's user, 0600, statefile's atomic write; no root process
// and no file nmb-bot opens). nmb-bot asks for them over the daemon's socket (bot.settings, a
// verb only the bot and root may call) at its start and once a minute, and restarts itself when
// they changed. The bot's secrets stay in bot-secret.

const (
	botConfFile  = "bot-settings.conf"
	botConfBytes = 1024
)

// botConf is config.BotSettings over the file.
type botConf struct{ p Places }

func (b botConf) rule() statefile.FileRule {
	r := b.p.fileRule()
	r.MaxBytes = botConfBytes
	return r
}

// Read is the file's valid lines ("key = value" of a bot key, checked as from the page); a
// missing file is an empty map.
func (b botConf) Read() (map[string]string, error) {
	dir, err := b.p.openState()
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	data, err := dir.Read(botConfFile, b.rule())
	if statefile.ReasonOf(err) == statefile.ReasonMissing {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	return parseBotConf(data), nil
}

func parseBotConf(data []byte) map[string]string {
	keys := schema.Load()
	out := map[string]string{}
	for _, line := range bytes.Split(data, []byte("\n")) {
		k, v, ok := strings.Cut(string(line), " = ")
		if !ok || !slices.Contains(config.BotKeys(), k) {
			continue
		}
		if canon, code := config.CheckBotValue(keys, k, v); code == "" {
			out[k] = canon
		}
	}
	return out
}

// Write replaces the file; an empty map removes it.
func (b botConf) Write(values map[string]string) error {
	dir, err := b.p.openState()
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	if len(values) == 0 {
		if err := dir.Remove(botConfFile); statefile.ReasonOf(err) != statefile.ReasonMissing {
			return err
		}
		return nil
	}
	names := make([]string, 0, len(values))
	for k := range values {
		names = append(names, k)
	}
	sort.Strings(names)
	var buf bytes.Buffer
	for _, k := range names {
		buf.WriteString(k + " = " + values[k] + "\n")
	}
	return dir.WriteAtomic(botConfFile, buf.Bytes(), b.rule())
}

// botConfVerb is bot.settings: the stored values by key (unset keys absent).
func botConfVerb(b botConf) ipc.Verb {
	return ipc.Verb{Spec: ipc.Spec{Name: routerd.VerbBotSettings, Callers: ipc.Callers{Components: []string{routerd.RootComponent}}},
		Handle: func(context.Context, *ipc.Request) (any, error) {
			m, err := b.Read()
			if err != nil {
				return nil, ipc.NewError(ipc.CodeUnavailable, "the bot settings cannot be read")
			}
			return map[string]map[string]string{"values": m}, nil
		}}
}
