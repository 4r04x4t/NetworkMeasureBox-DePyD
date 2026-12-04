//go:build !router

// Package config is the settings area of the general build's web API (brief S-02, part S-02d):
// config.get and config.set for the speed keys the web page may set (speedconf's WebTable, the
// [iperf] and [speedtest] keys of package RT-WEB-2). Member names are the API names of
// spec/config/keys.json (through internal/config/schema, generated from it); the values are
// checked by the WebTable, the same typed check root's file passes. Handlers only parse and format.
//
// config.set order (brief 4.4): the area's rate, every member checked (all or nothing), the
// password re-check for the request's session (Request.Confirm, counted by the login limiter),
// then one write of the override file. Members not sent are not changed; "clear" removes the web
// value of the keys named. A key the web may not write is 403 forbidden, a name that is no key
// 400 unknown_field.
//
// Wiring (S-02w, the integrator's): fulld makes the area with New (Settings over routerd's
// WebSettings and speedconf.ReadMerged, Table = speedconf.NewWebTable(limits)) and calls
// Register(srv) before Serve.
package config

import (
	"errors"
	"sync"

	"nmb/internal/clock"
	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/web/server"
)

// Settings is the area's store of the speed settings: the merged read (root's nmb.conf with the
// override, read fresh on every call) and the override file (routerd's WebSettings).
type Settings interface {
	// Read is root's file merged with the override (speedconf.ReadMerged), read fresh.
	Read() speedconf.Settings
	// Write replaces the override file atomically; speedconf.ErrNoStick without the data stick.
	Write(data []byte) error
	// Remove deletes the override file (a missing file is no error); ErrNoStick as Write.
	Remove() error
}

// Registrar is where the area puts its routes (*server.Server).
type Registrar interface {
	Register(server.Route) error
}

// Deps are everything the area uses, all passed in.
type Deps struct {
	Clock    clock.Clock
	Settings Settings
	// Table is the web table of the build's engine limits (speedconf.NewWebTable).
	Table *speedconf.WebTable
	// Root is root's nmb.conf, read fresh for the settings list (config.keys, the CLI's list):
	// the values of the keys the build reads from it alone. Folder "": unknown (source
	// unreadable).
	Root speedconf.Source
	// Audit gets one line per accepted change: the event (web_settings_changed or
	// web_settings_reset) and the API names changed; never a value. nil: not logged.
	Audit func(event string, names []string)
	// Bot is the bot settings file (package BOTCONF); nil: the bot's keys are not set here.
	Bot BotSettings
	// Box is the box settings file (package SETWEB, BoxKeys); nil: those keys are not set here.
	Box BotSettings
}

// Area is the settings area: its name map, its limit and its one-save-at-a-time lock.
type Area struct {
	d      Deps
	names  names
	groups []group // the keys of nmbd's own files (bot, box)
	keys   *schema.Table
	base   clock.Mono

	save    sync.Mutex // one save at a time: the read, the check, the re-check and the write
	mu      sync.Mutex // guards changes
	changes window
}

// New checks the dependencies and builds the name map from the web table and keys.json.
func New(d Deps) (*Area, error) {
	if d.Clock == nil || d.Settings == nil || d.Table == nil {
		return nil, errors.New("web/api/config: missing dependency")
	}
	keys := schema.Load()
	n, err := buildNames(d.Table, keys)
	if err != nil {
		return nil, err
	}
	groups, err := newGroups(d, keys)
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		for _, e := range g.keys {
			for name, key := range n.forbidden {
				if key == e.key {
					delete(n.forbidden, name)
				}
			}
		}
	}
	return &Area{d: d, names: n, groups: groups, keys: keys, base: d.Clock.Mono(),
		changes: newWindow(settingsGap, settingsWindow, settingsPerHour)}, nil
}

// Register adds the area's routes.
func (a *Area) Register(r Registrar) error {
	for _, rt := range a.routes() {
		if err := r.Register(rt); err != nil {
			return err
		}
	}
	return nil
}
