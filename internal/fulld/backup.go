//go:build !router

package fulld

import (
	"context"
	"errors"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/routerd"
	"nmb/internal/statefile"
	"nmb/internal/web/api/backup"
	"nmb/internal/web/server"
)

// backupArea registers backup.* (settings backup and restore): root's file read as Read reads
// it, the override file through the daemon's own state folder, and the blocker's and nmb-wg's
// settings over their control sockets with the calls the adblock and wg areas make.
func (p Places) backupArea(clk clock.Clock) area {
	ws, src := p.webSettings(), p.speedconfSource()
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		a, err := backup.New(backup.Deps{
			Clock:          clk,
			Config:         func() (string, error) { return rootText(src) },
			Overrides:      func() (string, error) { return overrideText(ws) },
			CheckOverrides: func(s string) error { return checkOverride(src, ws.ws.Limits, s) },
			WriteOverrides: func(s string) error {
				if s == "" {
					return ws.Remove()
				}
				return ws.Write([]byte(s))
			},
			Adblock:   func(ctx context.Context) (backup.AdblockPart, error) { return adblockPart(ctx, clk) },
			AdblockDo: func(ctx context.Context, op backup.Op) (bool, string, error) { return adblockDo(ctx, clk, op) },
			WG:        func(ctx context.Context) (backup.WGPart, error) { return wgPart(ctx, clk) },
			WGDo:      func(ctx context.Context, op backup.Op) (bool, string, error) { return wgDo(ctx, clk, op) },
			Audit:     gp.Audit,
			Files:     storedFiles{p},
			Reset:     backup.Reset{EraseHistory: p.markHistoryErase, PageFiles: p.removePageFiles},
		})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}

// overrideText is the override file; "" when there is none.
func overrideText(ws webSettings) (string, error) {
	b, err := ws.ws.Read()
	var se *statefile.Error
	if errors.As(err, &se) && se.Reason == statefile.ReasonMissing {
		return "", nil
	}
	return string(b), err
}

// checkOverride takes an override the daemon would read whole (or not read at all, because
// root's file does not allow the page's settings).
func checkOverride(src speedconf.Source, lim speedconf.WebLimits, s string) error {
	if s == "" {
		return nil
	}
	got := speedconf.ReadMerged(src, speedconf.Overlay{Read: func() ([]byte, error) { return []byte(s), nil }, Limits: lim})
	if st := got.Override.State; st != speedconf.OverrideApplied && st != speedconf.OverrideOff {
		return errors.New("override refused: " + got.Override.Code)
	}
	return nil
}

// rootText is root's settings file as text (speedconf.ReadRaw's checked open).
func rootText(src speedconf.Source) (string, error) {
	b, state, reason := speedconf.ReadRaw(src)
	if state != speedconf.StateOK {
		return "", errors.New("root settings: " + string(state) + " " + reason)
	}
	return string(b), nil
}

// removePageFiles removes the settings the page keeps besides the override file: dynamic DNS
// and the collector upload (with its cursor). The box id stays: it is the box's, not a setting.
func (p Places) removePageFiles() error {
	if err := (dyndnsStore{p}).Remove(); err != nil {
		return err
	}
	return collectorStore{p}.Remove()
}
