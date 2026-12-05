//go:build !router

package general

import (
	"strings"
	"testing"

	"nmb/internal/bot/tgapi"
)

func withText(u tgapi.Update, text string) tgapi.Update {
	u.Message.Text = text
	return u
}

// BOT-LIVE: only a private sender whose message is exactly the owner's code is printed; a
// stranger who just writes to the bot (the old pairing took any such sender), a wrong code, a
// forwarded code and a group are not.
func TestPairCodeOnlyTheCode(t *testing.T) {
	fwd := withText(private(99, 999_990), "ABCD2345")
	fwd.Message.ForwardOrigin = []byte(`{}`)
	group := tgapi.Update{Message: &tgapi.Message{Date: 999_990, Text: "ABCD2345", Chat: tgapi.Chat{ID: -5, Type: "group"}, From: &tgapi.User{ID: 77}}}
	api := &cmdAPI{updates: []tgapi.Update{withText(private(42, 999_990), "/start abcd2345"), withText(private(7, 999_995), "hello"),
		withText(private(8, 999_995), "ABCD2346"), fwd, group}}
	c, out, _ := cmdBed(t, api, nil, nil)
	if code := PairCode(c, strings.NewReader("code = ABCD2345\n")); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if got := out.String(); got != "id 42 seen 10 s ago\n" {
		t.Fatalf("got %q", got)
	}
	if len(api.polled) != 1 || api.polled[0] != 0 {
		t.Fatalf("offsets %v", api.polled)
	}
	for _, bad := range []string{"", "code = ABC", "code = ABCD234O", "ABCD2345"} {
		c, _, _ := cmdBed(t, &cmdAPI{}, nil, nil)
		if PairCode(c, strings.NewReader(bad)) != 1 {
			t.Errorf("%q taken", bad)
		}
	}
}
