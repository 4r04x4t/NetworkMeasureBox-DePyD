//go:build !router

package general

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"nmb/internal/bot/secret"
	"nmb/internal/bot/tg"
	"nmb/internal/bot/tgapi"
	"nmb/internal/testbed/clock"
)

const cmdToken = "123456789:AAEhBP0av28bQ2Y8C1z0c3QF9WLyP6n2Gjk"

type cmdAPI struct {
	updates []tgapi.Update
	out     tg.Outcome
	sent    []int64
	polled  []int64
}

func (a *cmdAPI) GetUpdates(_ context.Context, offset int64, _ time.Duration) (tgapi.Batch, tg.Result) {
	a.polled = append(a.polled, offset)
	return tgapi.Batch{Updates: a.updates}, tg.Result{Outcome: tg.OK}
}

func (a *cmdAPI) SendMessage(_ context.Context, chat int64, _ string) tg.Result {
	a.sent = append(a.sent, chat)
	if a.out == "" {
		return tg.Result{Outcome: tg.OK}
	}
	return tg.Result{Outcome: a.out}
}

func (a *cmdAPI) Close() {}

func cmdBed(t *testing.T, api *cmdAPI, chats []int64, lock error) (Command, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	var out, errOut bytes.Buffer
	return Command{
		Secret: func() (secret.Settings, secret.Reason) {
			tok, _ := secret.NewToken([]byte(cmdToken))
			return secret.Settings{Token: tok, ChatIDs: chats, Language: "hu", Name: "NMB"}, ""
		},
		Lock:   func() error { return lock },
		API:    func(secret.Token) CommandAPI { return api },
		Clock:  clock.New(time.Unix(1_000_000, 0), time.UTC),
		Stdout: &out, Stderr: &errOut,
	}, &out, &errOut
}

func private(id, date int64) tgapi.Update {
	return tgapi.Update{Message: &tgapi.Message{Date: date, Chat: tgapi.Chat{ID: id, Type: "private"}, From: &tgapi.User{ID: id}}}
}

// BOT-WEB: --pair of the general build prints the private senders with their age, marks the
// listed one, confirms nothing (offset 0) and skips groups, bots and relayed messages.
func TestPairPrintsPrivateSenders(t *testing.T) {
	group := tgapi.Update{Message: &tgapi.Message{Date: 999_990, Chat: tgapi.Chat{ID: -5, Type: "group"}, From: &tgapi.User{ID: 77}}}
	bot := tgapi.Update{Message: &tgapi.Message{Date: 999_990, Chat: tgapi.Chat{ID: 88, Type: "private"}, From: &tgapi.User{ID: 88, IsBot: true}}}
	fwd := private(99, 999_990)
	fwd.Message.ForwardOrigin = []byte(`{}`)
	api := &cmdAPI{updates: []tgapi.Update{private(42, 999_990), private(7, 999_000), group, bot, fwd}}
	c, out, _ := cmdBed(t, api, []int64{7}, nil)
	if code := Pair(c); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if got, want := out.String(), "id 7 seen 1000 s ago (listed)\nid 42 seen 10 s ago\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if len(api.polled) != 1 || api.polled[0] != 0 {
		t.Fatalf("offsets %v: an update was confirmed", api.polled)
	}
}

// BOT-WEB: no secret, or no filter, is a refusal before any call to Telegram.
func TestCommandRefusals(t *testing.T) {
	api := &cmdAPI{}
	c, out, errOut := cmdBed(t, api, []int64{7}, errors.New("no filter"))
	if Pair(c) != 1 || Check(c) != 1 || len(api.polled)+len(api.sent) != 0 || out.Len() != 0 ||
		!strings.Contains(errOut.String(), "pair refused: no_seccomp_filter") {
		t.Fatalf("without the filter: %q %q", out.String(), errOut.String())
	}
	c, _, errOut = cmdBed(t, api, nil, nil)
	if Check(c) != 1 || len(api.sent) != 0 || !strings.Contains(errOut.String(), "check refused: no_chat_ids") {
		t.Fatalf("check without chats: %q", errOut.String())
	}
	c.Secret = func() (secret.Settings, secret.Reason) { return secret.Settings{}, secret.ReasonNotRoot }
	if Pair(c) != 1 || len(api.polled) != 0 {
		t.Fatal("pair without the secret asked Telegram")
	}
	if strings.Contains(errOut.String(), cmdToken) {
		t.Fatal("the token was printed")
	}
}

// BOT-WEB: --check sends to every listed chat and fails unless all took it.
func TestCheckCounts(t *testing.T) {
	api := &cmdAPI{}
	c, out, _ := cmdBed(t, api, []int64{7, 8}, nil)
	if Check(c) != 0 || out.String() != "sent 2 of 2\n" || len(api.sent) != 2 {
		t.Fatalf("all: %q %v", out.String(), api.sent)
	}
	api = &cmdAPI{out: tg.Unauthorized}
	c, out, _ = cmdBed(t, api, []int64{7, 8}, nil)
	if Check(c) != 1 || out.String() != "sent 0 of 2\n" || len(api.sent) != 1 {
		t.Fatalf("bad token: %q %v", out.String(), api.sent)
	}
}
