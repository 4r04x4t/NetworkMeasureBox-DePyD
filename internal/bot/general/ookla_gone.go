//go:build !router

package general

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"time"

	"nmb/internal/bot"
)

// The Ookla server alert (OOKLA-FAILOVER): nmbd's status record names the chosen Ookla server
// that failed on its side in 3 runs in a row (speed_ookla_server_gone); the bot tells every
// listed chat once per such server, beside the loss and latency alerts, at most goneMaxPerDay
// messages a day. The router's alert engine is not changed.
const (
	EventOoklaGone = "bot_ookla_gone"
	goneMaxPerDay  = 2
)

// goneID reads the member: a whole number 1..2^31-1; 0 when absent or not one.
func goneID(details []byte) uint32 {
	var members map[string]json.RawMessage
	if json.NewDecoder(bytes.NewReader(details)).Decode(&members) != nil {
		return 0
	}
	raw := bytes.Trim(bytes.TrimSpace(members["speed_ookla_server_gone"]), `"`)
	n, err := strconv.ParseUint(string(raw), 10, 32)
	if err != nil || n < 1 || n > 1<<31-1 {
		return 0
	}
	return uint32(n)
}

// goneWatch says each newly named server once; a record without one ends the series.
type goneWatch struct {
	told uint32
	sent []time.Duration // the times of the messages of the last day
}

func (w *goneWatch) observe(id uint32, now time.Duration) bool {
	if id == 0 {
		w.told = 0
		return false
	}
	if id == w.told {
		return false
	}
	keep := w.sent[:0]
	for _, t := range w.sent {
		if now-t < 24*time.Hour {
			keep = append(keep, t)
		}
	}
	w.sent = keep
	if len(w.sent) >= goneMaxPerDay {
		return false // held back: told when it may be (no state changed)
	}
	w.told, w.sent = id, append(w.sent, now)
	return true
}

// goneLoop asks nmbd's record every qualityEvery and sends the alert to every listed chat.
func goneLoop(ctx context.Context, d Deps, send *Paced) {
	if d.Details == nil || len(d.Settings.ChatIDs) == 0 {
		return
	}
	texts := qualityTextsOf(d.Settings.Language)
	w := &goneWatch{}
	base := d.Clock.Mono()
	tick := d.Clock.NewTicker(qualityEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C():
		}
		ask, cancel := d.Clock.WithTimeout(ctx, qualityAskLimit)
		details, ok := d.Details(ask)
		cancel()
		if !ok {
			continue
		}
		id := goneID(details)
		if !w.observe(id, d.Clock.Mono().Sub(base)) {
			continue
		}
		d.Log.Emit(bot.LevelInfo, EventOoklaGone, bot.Code("server", strconv.FormatUint(uint64(id), 10)))
		text := qualityText(texts, d.Settings.Name, qualityNote{key: "ookla_gone", value: strconv.FormatUint(uint64(id), 10)})
		for _, chat := range d.Settings.ChatIDs {
			send.SendMessage(ctx, chat, text)
		}
	}
}
