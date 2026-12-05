//go:build !router

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/testbed/tier"

	"nmb/internal/bot"
	"nmb/internal/clock"
	obslog "nmb/internal/obs/log"
	"nmb/internal/obs/logsock"
	"nmb/internal/obs/svclog"
)

// TestBotLogSocket (SMALLGAPS a): the bot's lines go to stdout unchanged and, through the
// log-only socket, to nmbd's uid; another uid gets nothing; levels and values are kept.
func TestBotLogSocket(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "log.sock")
	var out bytes.Buffer
	me := uint32(os.Getuid()) // #nosec G115 -- a uid
	w, serve := openLogSocket(&out, clock.New(nil, nil), me, dir, sock)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go serve(ctx)
	lg := bot.NewLogger(w, clock.New(nil, nil), 1)
	lg.Emit(bot.LevelWarn, bot.EventRefused, bot.Code("reason", "no_chat"), bot.Count("tries", 3))
	if !strings.Contains(out.String(), `"event":"bot_refused_no_secret"`) {
		t.Fatalf("stdout %q", out.String())
	}
	var pg obslog.Page
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rep, err := logsock.Call(ctx, sock, logsock.Request{Verb: svclog.VerbTail, Level: "warn"}, time.Now().Add(2*time.Second))
		if err != nil || !rep.OK || json.Unmarshal(rep.Tail, &pg) != nil {
			t.Fatalf("%v %+v", err, rep)
		}
		if len(pg.Records) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(pg.Records) != 1 || !strings.Contains(string(pg.Records[0]), `"level":"warn"`) ||
		!strings.Contains(string(pg.Records[0]), `"reason":"no_chat"`) || !strings.Contains(string(pg.Records[0]), `"tries":3`) {
		t.Fatalf("tail %s", pg.Records)
	}
	if fi, err := os.Stat(sock); err != nil || fi.Mode().Perm() != 0o666 {
		t.Fatalf("socket %v %v", fi, err)
	}
}

// TestBotLogSocketStranger: a peer of another uid gets no answer.
func TestBotLogSocketStranger(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "log.sock")
	_, serve := openLogSocket(&bytes.Buffer{}, clock.New(nil, nil), uint32(os.Getuid())+1, dir, sock) // #nosec G115 -- a uid
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go serve(ctx)
	if rep, err := logsock.Call(ctx, sock, logsock.Request{Verb: svclog.VerbGet}, time.Now().Add(2*time.Second)); err == nil {
		t.Fatalf("answered %+v", rep)
	}
}

// TestHarnessBotLogSocketLocked is tools/unit-harness.sh's bot run (SMALLGAPS a): the socket
// made before the bot's own seccomp filter, then answered under it (accept4, getsockopt
// SO_PEERCRED), inside nmb-bot.service's unit sandbox; skipped unless NMB_UNIT_HARNESS=1.
func TestHarnessBotLogSocketLocked(t *testing.T) {
	tier.Need(t, tier.Harness)
	tier.Require(t, "NMB_UNIT_HARNESS") // tools/unit-harness.sh
	dir := t.TempDir()
	sock := filepath.Join(dir, "log.sock")
	w, serve := openLogSocket(&bytes.Buffer{}, clock.New(nil, nil), uint32(os.Getuid()), dir, sock) // #nosec G115 -- a uid
	if err := lock(); err != nil {
		t.Fatalf("seccomp: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go serve(ctx)
	bot.NewLogger(w, clock.New(nil, nil), 1).Emit(bot.LevelInfo, bot.EventStart)
	rep, err := logsock.Call(ctx, sock, logsock.Request{Verb: svclog.VerbGet}, time.Now().Add(2*time.Second))
	if err != nil || !rep.OK {
		t.Fatalf("%v %+v", err, rep)
	}
	t.Logf("log.get under the filter: %s", rep.Log)
}
