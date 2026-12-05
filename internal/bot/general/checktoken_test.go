//go:build !router

package general

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"nmb/internal/bot/secret"
	"nmb/internal/bot/tg"
	"nmb/internal/bot/tgapi"
	"nmb/internal/testbed/clock"
)

type meAPI struct {
	out   tg.Outcome
	asked int
}

func (a *meAPI) GetMe(context.Context) (tgapi.Me, tg.Result) {
	a.asked++
	return tgapi.Me{ID: 1, Username: "b"}, tg.Result{Outcome: a.out}
}
func (a *meAPI) Close() {}

func runCheckToken(in string, api *meAPI) (int, string, string) {
	var out, errOut bytes.Buffer
	code := CheckToken(TokenCheck{In: strings.NewReader(in), Lock: func() error { return nil },
		API: func(secret.Token) MeAPI { return api }, Clock: clock.New(time.Unix(1_000_000, 0), time.UTC), Stdout: &out, Stderr: &errOut})
	return code, out.String(), errOut.String()
}

// BOT-LIVE: --check-token says what getMe said: ok, refused (401/404) or the failure's code; a
// line that is not a token is refused before Telegram is asked; the token is never printed.
func TestCheckToken(t *testing.T) {
	for _, c := range []struct {
		out      tg.Outcome
		code     int
		stdout   string
		inStderr string
	}{{tg.OK, 0, "token ok\n", ""}, {tg.Unauthorized, 1, "token refused\n", ""}, {tg.Offline, 1, "", "offline"}} {
		api := &meAPI{out: c.out}
		code, out, errOut := runCheckToken("token = "+cmdToken+"\n", api)
		if code != c.code || out != c.stdout || !strings.Contains(errOut, c.inStderr) || api.asked != 1 {
			t.Errorf("%s: %d %q %q", c.out, code, out, errOut)
		}
		if strings.Contains(out+errOut, "AAEh") {
			t.Fatal("the token printed")
		}
	}
	api := &meAPI{out: tg.OK}
	if code, out, _ := runCheckToken("token = nope\n", api); code != 1 || out != "" || api.asked != 0 {
		t.Fatalf("bad form asked Telegram: %d %q", code, out)
	}
}
