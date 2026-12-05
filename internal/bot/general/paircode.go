//go:build !router

package general

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"

	"nmb/internal/bot/secret"
	"nmb/internal/bot/tg"
	"nmb/internal/bot/tgapi"
)

// Pairing codes (package BOT-LIVE): the web page shows the owner a one-time code; only the
// person who sends exactly that code to the bot in a private chat can be paired, and the owner
// still confirms. A message without the code never pairs anyone.
const codeLine = "code = "

// codeOf reads "code = <code>" from the input (one line).
func codeOf(in io.Reader) (string, bool) {
	b, err := io.ReadAll(io.LimitReader(in, 64))
	if err != nil {
		return "", false
	}
	s, ok := strings.CutPrefix(strings.TrimSpace(string(b)), codeLine)
	return s, ok && secret.CodeOK(s)
}

// carriesCode: the message's whole text is the code, or "/start <code>" (the deep link), case
// folded, nothing else.
func carriesCode(text, code string) bool {
	t := strings.ToUpper(strings.TrimSpace(text))
	t = strings.TrimSpace(strings.TrimPrefix(t, "/START"))
	return t == code
}

// PairCode is --pair-code: like --pair, but it prints only the private senders whose message is
// exactly the code read from standard input. It stores nothing and confirms no update.
func PairCode(c Command, in io.Reader) int {
	code, ok := codeOf(in)
	if !ok {
		_, _ = fmt.Fprintln(c.Stderr, "nmb-bot: pair-code refused: bad_code")
		return 1
	}
	api, set, ok := c.open("pair-code", false)
	if !ok {
		return 1
	}
	defer api.Close()
	defer set.Token.Wipe()
	ctx, cancel := c.Clock.WithTimeout(context.Background(), commandBound)
	defer cancel()
	batch, res := api.GetUpdates(ctx, 0, 0)
	if res.Outcome != tg.OK {
		_, _ = fmt.Fprintf(c.Stderr, "nmb-bot: pair-code refused: %s\n", res.Outcome)
		return 1
	}
	seen := codeSenders(batch.Updates, code)
	ids := make([]int64, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	now := c.Clock.Wall().Unix()
	for _, id := range ids {
		if age := now - seen[id]; age >= 0 {
			_, _ = fmt.Fprintf(c.Stdout, "id %d seen %d s ago\n", id, age)
		}
	}
	return 0
}

// codeSenders are PrivateSenders limited to the messages that carry the code.
func codeSenders(updates []tgapi.Update, code string) map[int64]int64 {
	var with []tgapi.Update
	for _, u := range updates {
		if u.Message != nil && carriesCode(u.Message.Text, code) {
			with = append(with, u)
		}
	}
	return PrivateSenders(with)
}
