//go:build !router

package config

import (
	"errors"
	"maps"
	"slices"
	"strings"

	"nmb/internal/bot/secret"
	"nmb/internal/config/schema"
	"nmb/internal/config/value"
)

// The bot's keys (package BOTCONF; orchestrator 2026-12-03): the telegram.* keys nmb-bot applies
// at its start, set from this page and nmbd --config-set like the web table's keys, but kept in
// nmbd's own bot settings file (BotSettings), which nmb-bot asks for over nmbd's socket
// (bot.settings) and watches; it restarts itself when they change. Never a secret: the token and
// the chat ids stay in bot-secret.

// BotKeys are the keys of the bot settings file, in the list's order.
func BotKeys() []string {
	return []string{"telegram.daily_report", "telegram.language", "telegram.name", "telegram.notify_speed", "telegram.summary_hour"}
}

// BotSettings is the store of the bot's keys: the values set here by key, read fresh.
type BotSettings interface {
	Read() (map[string]string, error)
	// Write replaces the file with values (an empty map removes it).
	Write(values map[string]string) error
}

// ErrBotStore: the bot settings file cannot be read or written.
var ErrBotStore = errors.New("web/api/config: the bot settings cannot be read or written")

// componentBot is the apply list's name of nmb-bot.
const componentBot = "bot"

// botEntries are the bot keys as entries of the name map (their api_name, else the F-04a name).
func botEntries(keys *schema.Table) ([]entry, error) {
	var out []entry
	for _, name := range BotKeys() {
		k, ok := keys.Lookup(name)
		if !ok {
			return nil, errors.New("web/api/config: no key row for " + name)
		}
		if err := webWritable(k); err != nil {
			return nil, err
		}
		e := entry{key: name, api: k.APIName, typ: k.Type, allowed: slices.Clone(k.Allowed)}
		if e.api == "" {
			e.api = name
		}
		out = append(out, e)
	}
	return out, nil
}

// CheckBotValue is the canonical text of a bot key's value, or the refusal code: the key's type
// check, and for the name the bot's own rule.
func CheckBotValue(keys *schema.Table, name, text string) (string, string) {
	k, ok := keys.Lookup(name)
	if !ok || !slices.Contains(BotKeys(), name) {
		return "", "unknown_field"
	}
	res := value.Check(k, strings.TrimSpace(text))
	if !res.OK {
		if len(res.Problems) > 0 && res.Problems[0].Code != "" {
			return "", res.Problems[0].Code
		}
		return "", "invalid"
	}
	if name == "telegram.name" && !secret.ValidName(res.Text) {
		return "", "bad_name"
	}
	return res.Text, ""
}

// botValue is a bot key's value and source: the stored one ("web"), else the default.
func botValue(keys *schema.Table, stored map[string]string, name string) (string, string) {
	if v, ok := stored[name]; ok {
		if canon, code := CheckBotValue(keys, name, v); code == "" {
			return canon, sourceWeb
		}
	}
	k, _ := keys.Lookup(name)
	def, _ := k.Effective()
	return def, sourceDefault
}

const (
	sourceWeb     = "web"
	sourceDefault = "default"
)

// readBot is the stored map, empty without a store or file.
func (a *Area) readBot() (map[string]string, error) {
	if a.d.Bot == nil {
		return map[string]string{}, nil
	}
	m, err := a.d.Bot.Read()
	if err != nil {
		return nil, ErrBotStore
	}
	if m == nil {
		m = map[string]string{}
	}
	return maps.Clone(m), nil
}
