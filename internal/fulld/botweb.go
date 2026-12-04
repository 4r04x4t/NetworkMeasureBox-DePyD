//go:build !router

package fulld

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"nmb/internal/botact"
	"nmb/internal/clock"
	"nmb/internal/config/schema"
	"nmb/internal/routerd"
	"nmb/internal/statefile/kernrand"
	"nmb/internal/store"
	"nmb/internal/web/api/botweb"
	"nmb/internal/web/api/config"
	"nmb/internal/web/server"
)

// botactFolder is nmbd's request folder of the bot's page (made at install, 0700).
const botactFolder = "botact"

// botWebArea registers Settings -> Telegram bot (package BOT-WEB). nmbd writes the request file
// and, for a new token, the token file; the root helper nmb-botact-apply deletes the token file
// at once, runs the fixed nmb-bot verbs and publishes the bot's status.
func (p Places) botWebArea(clk clock.Clock) area {
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		dir := filepath.Join(p.StateRoot, folderName, botactFolder)
		event := func(string) {}
		if db := historyOf(gp); db != nil {
			event = func(kind string) {
				_, _ = db.AddEvent(context.Background(), store.Event{TS: clk.Wall(), Severity: "info", Source: botweb.EventSource, Kind: kind})
			}
		}
		a, err := botweb.New(botweb.Deps{
			Status:  func() (botact.Status, error) { return botact.ReadStatus(botact.StateDir) },
			Result:  func() (botact.Result, error) { return botact.ReadResult(botact.StateDir) },
			Helper:  func() bool { fi, err := os.Stat(botact.StateDir); return err == nil && fi.IsDir() },
			Write:   func(b []byte) error { return writeWant(dir, b) },
			Stage:   func(b []byte) error { return writeIn(dir, botact.TokenName, b) },
			Unstage: func() { _ = os.Remove(filepath.Join(dir, botact.TokenName)) },
			Conf:    botConf{p}.keepInStep,
			Random:  kernrand.Read, Now: clk.Wall, Audit: gp.Audit, Event: event})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}

// keepInStep sets the bot's language, name and speed notices in nmbd's bot settings, each
// checked by the settings page's own rule; the other keys are kept.
func (b botConf) keepInStep(language, name, notify string) error {
	m, err := b.Read()
	if err != nil {
		return err
	}
	keys := schema.Load()
	for k, v := range map[string]string{"telegram.language": language, "telegram.name": name, "telegram.notify_speed": notify} {
		canon, code := config.CheckBotValue(keys, k, v)
		if code != "" {
			return errors.New("fulld: a bot setting the settings page refuses: " + k)
		}
		m[k] = canon
	}
	return b.Write(m)
}
