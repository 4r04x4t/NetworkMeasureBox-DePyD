//go:build !router

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"slices"
	"time"

	"nmb/internal/clock"
	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/logsock"
	"nmb/internal/obs/svclog"
)

// The bot's lines on nmbd's Logs page (package SMALLGAPS a). The bot has no control socket and
// takes nothing from nmbd, so it gets the smallest one that does the job: a log-only socket
// (obs/logsock: log.get, log.level, log.tail, nothing else) in its own RuntimeDirectory, mode
// 0666 in a folder of mode 0711 (nmbd can reach the name but not list the folder), answered to
// nmbd's uid only (SO_PEERCRED). The bot's own lines (codes and counts only, bot/log.go) still go
// to the journal unchanged; a copy of each goes into an svclog ring (scrubbed again when written),
// which the socket reads. Nothing is written to flash.
const (
	botRunDir    = "/run/nmb-bot"
	botLogSocket = botRunDir + "/log.sock"
)

// openLogSocket opens the ring and the socket; it must run before the seccomp filter (chmod).
// On any failure the bot runs without it (the page lists the bot as unavailable) and stdout is
// the only log.
func openLogSocket(stdout io.Writer, clk clock.Clock, nmbd uint32, runDir, sock string) (io.Writer, func(context.Context)) {
	lg, err := svclog.Open(obslog.CompBot(), svclog.Options{RunDir: runDir})
	if err != nil {
		return stdout, func(context.Context) {}
	}
	ln, err := logsock.Listen(sock)
	if err != nil {
		lg.Close()
		return stdout, func(context.Context) {}
	}
	s := &logsock.Server{Listener: ln, PeerUID: nmbd, Log: lg, Now: clk.Wall}
	return io.MultiWriter(stdout, mirror{l: lg.Logger()}), func(ctx context.Context) { _ = s.Serve(ctx) }
}

// The ring's one event: the bot's own event code is its value "event".
const (
	eventBotLine = "bot_line"
	msgBotLine   = "a line of the bot"
)

// mirror copies the bot's JSON lines into the structured log, keeping the level, the bot's event (as the value "event") and the values.
type mirror struct{ l *obslog.Logger }

func (m mirror) Write(p []byte) (int, error) {
	for _, line := range bytes.Split(p, []byte{'\n'}) {
		var in struct {
			Level  string                     `json:"level"`
			Event  string                     `json:"event"`
			Values map[string]json.RawMessage `json:"values"`
		}
		if len(line) == 0 || json.Unmarshal(line, &in) != nil {
			continue
		}
		fs := make([]obslog.Field, 0, len(in.Values)+1)
		fs = append(fs, obslog.Code("event", in.Event))
		for _, k := range slices.Sorted(maps.Keys(in.Values)) {
			raw := in.Values[k]
			var n int64
			var s string
			switch {
			case json.Unmarshal(raw, &n) == nil:
				fs = append(fs, obslog.Int(k, n))
			case json.Unmarshal(raw, &s) == nil:
				fs = append(fs, obslog.Code(k, s))
			}
		}
		switch in.Level {
		case "error":
			m.l.Error(eventBotLine, msgBotLine, nil, fs...)
		case "warn":
			m.l.Warn(eventBotLine, msgBotLine, fs...)
		default:
			m.l.Info(eventBotLine, msgBotLine, fs...)
		}
	}
	return len(p), nil
}
