//go:build !router

package general

import (
	"context"
	"fmt"
	"io"

	"nmb/internal/bot/secret"
	"nmb/internal/bot/tg"
	"nmb/internal/bot/tgapi"
	"nmb/internal/clock"
)

// MeAPI is the part of Telegram's API --check-token uses; tgapi.Client is the real one.
type MeAPI interface {
	GetMe(ctx context.Context) (tgapi.Me, tg.Result)
	Close()
}

// TokenCheck is what --check-token is given (package BOT-LIVE): the web page's root helper asks
// Telegram about a new token before it stores it, so that a token Telegram refuses is never
// stored and the page says bad_token.
type TokenCheck struct {
	In     io.Reader // "token = <token>" on standard input, never an argument
	Lock   func() error
	API    func(secret.Token) MeAPI
	Clock  clock.Clock
	Stdout io.Writer
	Stderr io.Writer
}

// CheckToken asks getMe once and prints one line: "token ok" (exit 0) or "token refused"
// (Telegram answered 401 or 404; exit 1). Any other failure prints its code on stderr only and
// exits 1. Nothing is stored and the token is never printed.
func CheckToken(c TokenCheck) int {
	data, why := readLines(c.In)
	defer clear(data)
	set := secret.Settings{}
	if why == "" {
		set, why = secret.Parse(data)
	}
	defer set.Token.Wipe()
	if why == "" && c.Lock() != nil {
		why = "no_seccomp_filter"
	}
	if why != "" {
		_, _ = fmt.Fprintf(c.Stderr, "nmb-bot: check-token refused: %s\n", why)
		return 1
	}
	api := c.API(set.Token)
	defer api.Close()
	ctx, cancel := c.Clock.WithTimeout(context.Background(), commandBound)
	defer cancel()
	_, res := api.GetMe(ctx)
	switch res.Outcome {
	case tg.OK:
		_, _ = fmt.Fprintln(c.Stdout, "token ok")
		return 0
	case tg.Unauthorized:
		_, _ = fmt.Fprintln(c.Stdout, "token refused")
	default:
		_, _ = fmt.Fprintf(c.Stderr, "nmb-bot: check-token: %s\n", res.Outcome)
	}
	return 1
}
