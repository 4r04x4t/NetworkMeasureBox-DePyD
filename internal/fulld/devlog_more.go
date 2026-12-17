//go:build !router

package fulld

import (
	"context"
	"encoding/json"
	"nmb/internal/clock"
	"path/filepath"
	"time"

	"nmb/internal/obs/log"
	"nmb/internal/obs/logsock"
	"nmb/internal/obs/svclog"
	"nmb/internal/ooklasvc"
	"nmb/internal/update"
	"nmb/internal/web/api/devlog"
)

// The log sources of the services without a log verb of their own before package SMALLGAPS:
// nmb-ookla (its socket's log verbs), nmb-bot (its log-only socket in its RuntimeDirectory) and
// the update helper (a bounded ring file it writes in the staging folder, read here read-only).

// BotLogSocket is nmb-bot's log-only socket (cmd/nmb-bot, packaging/systemd/nmb-bot.service).
const BotLogSocket = botRunDir + "/log.sock"

// ooklaLogCall sends a log verb to nmb-ookla's socket.
func ooklaLogCall(dial ooklasvc.Dial, clk clock.Clock, deadline func() time.Time) sockCall {
	call := ooklasvc.LogCall(dial)
	return func(ctx context.Context, verb, l, q string, m, max, n int) (json.RawMessage, json.RawMessage, error) {
		ctx, cancel := clk.WithTimeout(ctx, deadline().Sub(clk.Wall()))
		defer cancel()
		return call(ctx, ooklasvc.Request{Op: verb, Level: l, Minutes: m, MaxMinutes: max, By: "owner", Q: q, Limit: n})
	}
}

// botLogCall sends a log verb to nmb-bot's log socket.
func botLogCall(path string, deadline func() time.Time) sockCall {
	return func(ctx context.Context, verb, l, q string, m, max, n int) (json.RawMessage, json.RawMessage, error) {
		rep, err := logsock.Call(ctx, path,
			logsock.Request{Verb: verb, Level: l, Minutes: m, MaxMinutes: max, By: "owner", Q: q, Limit: n}, deadline())
		if err == nil && !rep.OK {
			err = errRefused()
		}
		return rep.Log, rep.Tail, err
	}
}

// updateSource reads the update helper's ring file. The helper is a oneshot: it has no
// run-time level (Level nil), and its level is the configured info.
func updateSource(dir string) devlog.Source {
	return devlog.Source{Name: "update",
		Get: func(context.Context) (svclog.State, error) {
			return svclog.State{Component: log.CompUpdate().String(), Level: "info", Configured: "info"}, nil
		},
		Tail: func(_ context.Context, lv, q string, n int) (log.Page, error) {
			pg, ok := update.TailLog(dir, lv, q, n)
			if !ok {
				return log.Page{}, errRefused()
			}
			return pg, nil
		}}
}

// moreSources are the services' sources over their sockets and the update ring.
func (p Places) moreSources(clk clock.Clock, bound func() time.Time) []devlog.Source {
	botSrc := socketSource("bot", botLogCall(BotLogSocket, bound))
	botSrc.Purge = func(ctx context.Context) ([]log.Cleared, error) {
		rep, err := logsock.Call(ctx, BotLogSocket, logsock.Request{Verb: svclog.VerbPurge, By: "owner"}, bound())
		if err == nil && !rep.OK {
			return nil, errRefused()
		}
		if err != nil {
			return nil, err
		}
		var out []log.Cleared
		_ = json.Unmarshal(rep.Purged, &out)
		return out, nil
	}
	return []devlog.Source{socketSource("adblock", adblockLogCall(bound)), socketSource("wg", wgLogCall(bound)),
		botSrc,
		socketSource("ookla", ooklaLogCall(ooklaDial, clk, bound)),
		updateSource(filepath.Join(p.StateRoot, folderName, updateFolder))}
}
