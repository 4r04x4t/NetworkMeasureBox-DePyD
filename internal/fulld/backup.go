//go:build !router

package fulld

import (
	"context"
	"errors"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/netdsvc"
	"nmb/internal/routerd"
	"nmb/internal/statefile"
	"nmb/internal/web/api/backup"
	"nmb/internal/web/server"
)

// backupArea registers backup.* (settings backup and restore): root's file read as Read reads
// it, the override file through the daemon's own state folder, and the blocker's and nmb-wg's
// settings over their control sockets with the calls the adblock and wg areas make.
func (p Places) backupArea(dial netdsvc.Dial, clk clock.Clock) area {
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		a, err := backup.New(p.backupDeps(dial, clk, gp.Audit))
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}

// backupDeps are the backup area's parts; the bot's backup verbs (botactions.go) use the same.
func (p Places) backupDeps(dial netdsvc.Dial, clk clock.Clock, audit func(string, []string)) backup.Deps {
	ws, src := p.webSettings(), p.speedconfSource()
	return backup.Deps{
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
		Audit:     audit,
		Files:     storedFiles{p},
		Reset:     backup.Reset{EraseHistory: p.markHistoryErase, PageFiles: func() error { return p.removePageFiles(dial, clk) }},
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

// removePageFiles removes the settings the page keeps besides the override file: dynamic DNS,
// the collector upload (with its cursor) and the port forwards, whose list nmb-netd also drops
// (an empty firewall.forward.set; netd not answering fails the reset's page part). The box id
// stays: it is the box's, not a setting.
func (p Places) removePageFiles(dial netdsvc.Dial, clk clock.Clock) error {
	if err := (dyndnsStore{p}).Remove(); err != nil {
		return err
	}
	if err := (collectorStore{p}).Remove(); err != nil {
		return err
	}
	if dial != nil {
		ctx, cancel := clk.WithTimeout(context.Background(), resetNetdBound)
		defer cancel()
		a, err := netdsvc.CallForward(ctx, dial, clk, netdsvc.ForwardRequest{})
		if err != nil {
			return err
		}
		if !a.Applied || a.Code != "" || a.Active != 0 { // busy, save_failed, unsupported: netd still holds a list
			return errResetForwards
		}
	}
	return portfwdStore{p}.Remove()
}

// errResetForwards: nmb-netd did not drop and keep an empty list; the page's copy stays.
const errResetForwards = backupError("fulld: nmb-netd did not clear the port forwards")

// backupError is an error that is a constant (fulld holds no package-level variable).
type backupError string

func (e backupError) Error() string { return string(e) }

// resetNetdBound is the time the reset waits for nmb-netd's answer.
const resetNetdBound = 15 * time.Second
