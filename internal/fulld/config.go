//go:build !router

package fulld

import (
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/routerd"
	"nmb/internal/web/api/config"
	"nmb/internal/web/server"
)

// The settings area of the general web server (package S-02d, wired by S-02w): config.get and
// config.set over the web page's override file in the state folder (routerd.WebSettings, the
// daemon's user, mode 0600) merged over root's nmb.conf (speedconf.ReadMerged). The daemon's
// own speed settings read the same merge (Places.Speed), so a saved value is the one the next
// test uses. The audit lines carry the event and the API names only, never a value.

// webSettings is config.Settings over the override file and root's file.
type webSettings struct {
	ws  routerd.WebSettings
	src speedconf.Source
	bot botConf // the bot's keys (package BOTCONF)
	box boxConf // the box's keys (package SETWEB)
}

// Read is root's file, the web table's override over it, and the box settings file over both
// (package SETWEB): what every speed test and the data cap use.
func (s webSettings) Read() speedconf.Settings {
	conf := speedconf.ReadMerged(s.src, s.ws.Overlay())
	if conf.Override.State != speedconf.OverrideOff { // root's [web] actions lets the page set nothing
		speedconf.ApplyStored(&conf, s.box.stored())
	}
	return conf
}
func (s webSettings) Write(data []byte) error { return s.ws.Write(data) }
func (s webSettings) Remove() error           { return s.ws.Remove() }

// webSettings is the override file of p: the state folder, the daemon's file rule, the iPerf3
// engine's limits of the general build (the ranges the page may set).
func (p Places) webSettings() webSettings {
	lim := GeneralLimits()
	ws := routerd.WebSettings{Stick: p.openState, Rule: p.fileRule(),
		Limits: speedconf.WebLimits{MaxDuration: int64(lim.MaxDuration / time.Second), MaxStreams: int64(lim.MaxStreams)}}
	return webSettings{ws: ws, src: p.speedconfSource(), bot: botConf{p}, box: boxConf{p}}
}

// configArea registers the settings area on srv with the daemon's clock and audit, and starts
// the import of the boot partition's settings that the root helper hands over in stateDir
// (package MISCGAPS b; "" none).
func configArea(s webSettings, stateDir string) area {
	return func(srv *server.Server, p routerd.GeneralParts) error {
		a, err := config.New(config.Deps{Clock: p.Clock, Settings: s, Table: speedconf.NewWebTable(s.ws.Limits),
			Root: s.src, Audit: p.Audit, Bot: s.bot, Box: s.box})
		if err != nil {
			return err
		}
		if err := a.Register(srv); err != nil {
			return err
		}
		if stateDir != "" {
			startBootImport(stateDir, a, p)
		}
		return nil
	}
}
