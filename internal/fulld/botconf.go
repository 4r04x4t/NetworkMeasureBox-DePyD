//go:build !router

package fulld

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"

	"nmb/internal/config/schema"
	"nmb/internal/ipc"
	"nmb/internal/routerd"
	"nmb/internal/statefile"
	"nmb/internal/store/sqlite"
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

// Read is the file's valid lines ("key = value" of a bot key, checked as from the page); a
// missing file is an empty map.
func (b botConf) Read() (map[string]string, error) {
	return readKV(b.p, botConfFile, botConfBytes, parseBotConf)
}

// Write replaces the file; an empty map removes it.
func (b botConf) Write(values map[string]string) error {
	return writeKV(b.p, botConfFile, botConfBytes, values)
}

func parseBotConf(data []byte) map[string]string {
	return parseKV(data, config.BotKeys(), config.CheckBotValue)
}

// The box's settings (package SETWEB): the contract, the automatic engine choice, the default
// Ookla server and the data cap (config.BoxKeys), set from the web page or nmbd --config-set,
// kept like the bot's file in the daemon's state folder (the daemon's user, 0600, atomic write)
// and read fresh by the daemon at every settings read (webSettings.Read) and report (readISP).
const (
	boxConfFile  = "box-settings.conf"
	boxConfBytes = 8192
)

// boxConf is config.BotSettings over the box settings file.
type boxConf struct{ p Places }

func (b boxConf) Read() (map[string]string, error) {
	return readKV(b.p, boxConfFile, boxConfBytes, parseBoxConf)
}

func (b boxConf) Write(values map[string]string) error {
	return writeKV(b.p, boxConfFile, boxConfBytes, values)
}

func parseBoxConf(data []byte) map[string]string {
	return parseKV(data, config.BoxKeys(), config.CheckBoxValue)
}

// stored is the box file's values; nothing when it cannot be read (root's file and the defaults
// then decide, as before the page set anything).
func (b boxConf) stored() map[string]string {
	if b.p.StateRoot == "" {
		return nil
	}
	m, err := b.Read()
	if err != nil {
		return nil
	}
	return m
}

// readKV reads one of the daemon's key files; a missing file is an empty map.
func readKV(p Places, name string, most int, parse func([]byte) map[string]string) (map[string]string, error) {
	return readKVAt(StateOpener{Open: p.openState, Rule: p.fileRule()}, name, most, parse)
}

// readKVAt is readKV through a state folder opener.
func readKVAt(o StateOpener, name string, most int, parse func([]byte) map[string]string) (map[string]string, error) {
	if o.Open == nil {
		return map[string]string{}, nil
	}
	dir, err := o.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	r := o.Rule
	r.MaxBytes = int64(most)
	data, err := dir.Read(name, r)
	if statefile.ReasonOf(err) == statefile.ReasonMissing {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	return parse(data), nil
}

// parseKV takes the lines "key = value" of a key of list whose value check passes.
func parseKV(data []byte, list []string, check func(*schema.Table, string, string) (string, string)) map[string]string {
	keys := schema.Load()
	out := map[string]string{}
	for _, line := range bytes.Split(data, []byte("\n")) {
		k, v, ok := strings.Cut(string(line), " = ")
		if !ok || !slices.Contains(list, k) {
			continue
		}
		if canon, code := check(keys, k, v); code == "" {
			out[k] = canon
		}
	}
	return out
}

// writeKV replaces one of the daemon's key files; an empty map removes it. A value with a line
// break is refused (the values were checked; this keeps one line per key whatever the caller).
func writeKV(p Places, name string, most int, values map[string]string) error {
	dir, err := p.openState()
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	if len(values) == 0 {
		if err := dir.Remove(name); statefile.ReasonOf(err) != statefile.ReasonMissing {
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
		if strings.ContainsAny(k+values[k], "\r\n") {
			return errors.New("fulld: a settings value with a line break")
		}
		buf.WriteString(k + " = " + values[k] + "\n")
	}
	r := p.fileRule()
	r.MaxBytes = int64(most)
	return dir.WriteAtomic(name, buf.Bytes(), r)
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

// storedServerID is speedtest.server_id of the box settings file (package SETWEB): the Ookla
// server a test asks for; 0 (the program's choice) when it is not set or not readable.
func storedServerID(o StateOpener) uint32 {
	m, err := readKVAt(o, boxConfFile, boxConfBytes, parseBoxConf)
	if err != nil {
		return 0
	}
	n, err := strconv.ParseUint(m["speedtest.server_id"], 10, 32)
	if err != nil || n > 1<<31-1 {
		return 0
	}
	return uint32(n)
}

// retention is the [storage] keys of the box settings file for the database's prune (package
// SETWEB); not set or not readable: the spec's retention.
func (b boxConf) retention() sqlite.OwnerRetention {
	m := b.stored()
	var o sqlite.OwnerRetention
	if n, err := strconv.Atoi(m["storage.keep_days"]); err == nil {
		o.KeepDays = n
	}
	if n, err := strconv.ParseInt(m["storage.min_free_mb"], 10, 64); err == nil && n >= 0 && n <= 100000 {
		o.MinFreeBytes = n << 20
	}
	o.NoCleanup = m["storage.auto_cleanup"] == "false"
	return o
}
