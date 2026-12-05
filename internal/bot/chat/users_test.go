//go:build !router

package chat

import (
	"context"
	"strings"
	"testing"
	"time"

	"nmb/internal/bot/bottest"
	"nmb/internal/bot/secret"
)

// BOT-LIVE: /users lists the allowed chats by their last 4 digits only (never a whole id) and
// says where to change them; a stranger who asks gets only the not-authorised notice.
func TestUsersOwnerOnly(t *testing.T) {
	b := newBed(t, "en")
	text := b.one("/users")
	tail := secret.Tail(bottest.ChatA)
	if !strings.Contains(text, "(1 of 4): …"+tail) || !strings.Contains(text, "Settings → Telegram bot") {
		t.Fatalf("%q", text)
	}
	if secret.Tail(1234542) != "4542" || secret.Tail(7) != "0007" {
		t.Fatal("tail4")
	}
	st := msg(bottest.ChatB, "/users", time.Second)
	b.b.Handle(context.Background(), st, now(), true)
	got := b.rec.take()
	if len(got) != 1 || strings.Contains(got[0].Text, tail) {
		t.Fatalf("stranger: %+v", got)
	}
}
