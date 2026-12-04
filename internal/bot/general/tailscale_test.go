//go:build !router

package general

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"nmb/internal/bot/tg"
	"nmb/internal/bot/tgapi"
	"nmb/internal/tailscale"
	tclock "nmb/internal/testbed/clock"
)

type textRec struct {
	apiRec
	texts []string
}

func (a *textRec) SendKeyboard(ctx context.Context, chat int64, text string, _ tgapi.Keyboard) tg.Result {
	a.texts = append(a.texts, text)
	return a.apiRec.SendMessage(ctx, chat, text)
}

// TestTailscaleCommand (TS-INSTALL): the owner's fresh /tailscale gets the state, and the login
// link while a login is needed; a stranger, a group, an old message, another command and a
// second ask within tsQuiet do not; the log has the state, never the link.
func TestTailscaleCommand(t *testing.T) {
	start := tsStart
	clk := tclock.New(start, nil)
	api := &textRec{apiRec: apiRec{clk: clk, start: start}}
	var logb bytes.Buffer
	link := "https://login.tailscale.com/a/1a2b3c4d5e6f"
	st := tailscale.Status{State: tailscale.StateNeedsLogin, LoginURL: &link}
	var rerr error
	asked := 0
	d := Deps{Clock: clk, Settings: settings(t), Log: logger(clk, &logb),
		Tailscale: func(context.Context, time.Time) (tailscale.Status, error) { asked++; return st, rerr }}
	ts := newTSCmd(d, NewPaced(api, clk, Pace{ChatGap: 0, PerSecond: 100}, d.Log))
	ctx := context.Background()
	for _, c := range []struct {
		j    job
		took bool
	}{
		{tsMsg(77, 77, "private", "/tailscale", 0), false},                // a stranger: on to chat (its id notice)
		{tsMsg(-5, 4242, "group", "/tailscale", 0), false},                // a group
		{tsMsg(4242, 4242, "private", "/status", 0), false},               // another command
		{tsMsg(4242, 4242, "private", "/tailscale", 5*time.Minute), true}, // old: dropped
		{tsMsg(4242, 4242, "private", "/mesh", 5*time.Minute), true},      // Python's alias, old: dropped
	} {
		if got := ts.handle(ctx, c.j); got != c.took {
			t.Fatalf("%q took %v", c.j.u.Message.Text, got)
		}
	}
	if asked != 0 || len(api.texts) != 0 {
		t.Fatalf("asked %d sent %v", asked, api.texts)
	}
	if !ts.handle(ctx, tsMsg(4242, 4242, "private", "/tailscale@NmbBot", 0)) || len(api.texts) != 1 || !strings.Contains(api.texts[0], link) {
		t.Fatalf("sent %v", api.texts)
	}
	if !ts.handle(ctx, tsMsg(4242, 4242, "private", "/tailscale", 0)) || len(api.texts) != 1 {
		t.Fatal("a second ask within tsQuiet was answered")
	}
	ip, name := "100.64.0.7", "box.tail1.ts.net"
	st = tailscale.Status{State: tailscale.StateRunning, IPv4: &ip, DNSName: &name}
	for _, err := range []error{nil, tailscale.ErrNotRunning, errors.New("boom")} {
		clk.Advance(tsQuiet)
		rerr = err
		ts.handle(ctx, tsMsg(4242, 4242, "private", "/tailscale", 0))
	}
	want := []string{"Tailscale: running\nIPv4: 100.64.0.7\nMagicDNS: box.tail1.ts.net", "Tailscale is not running on the box.", "Tailscale could not be read."}
	if strings.Join(api.texts[1:], "|") != strings.Join(want, "|") {
		t.Fatalf("sent %q", api.texts[1:])
	}
	if strings.Contains(logb.String(), "login.tailscale") || !strings.Contains(logb.String(), EventTailscale) {
		t.Fatalf("log %s", logb.String())
	}
}

// Without a Tailscale reader the command is not there.
func TestTailscaleNoReader(t *testing.T) {
	if (*tsCmd)(nil).handle(context.Background(), tsMsg(4242, 4242, "private", "/tailscale", 0)) {
		t.Fatal("no reader: the command is not there")
	}
}

// tsStart is the fake clock's start in the Tailscale command tests.
var tsStart = time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)

// tsMsg is a message of age before tsStart in a chat of the given type.
func tsMsg(chat, from int64, typ, text string, age time.Duration) job {
	return job{u: tgapi.Update{Message: &tgapi.Message{Date: tsStart.Add(-age).Unix(), Chat: tgapi.Chat{ID: chat, Type: typ},
		From: &tgapi.User{ID: from}, Text: text}}, date: tsStart}
}
