//go:build !router

package general

import (
	"context"
	_ "embed" // the alert texts
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"nmb/internal/bot"
	"nmb/internal/config/schema"
)

//go:embed quality_texts.json
var qualityTexts []byte

// The keys of the loss and latency alerts (bot settings group, spec/config/keys.json).
const (
	keyOnLoss       = "telegram.alert_on_loss"
	keyOnLatency    = "telegram.alert_on_latency"
	keyLossPct      = "telegram.alert_loss_threshold_pct"
	keyLatencyMs    = "telegram.alert_latency_threshold_ms"
	qualityEvery    = 20 * time.Second
	qualityAskLimit = 10 * time.Second
	// EventQuality is the log event of a loss or latency message (kind and change, no value).
	EventQuality = "bot_quality_alert"
)

// DefaultQuality is the alerts as keys.json's defaults give them.
func DefaultQuality() Quality {
	var q Quality
	keys := schema.Load()
	for _, name := range []string{keyOnLoss, keyOnLatency, keyLossPct, keyLatencyMs} {
		if k, ok := keys.Lookup(name); ok {
			if def, ok := k.Effective(); ok {
				applyQualityKey(&q, name, def)
			}
		}
	}
	return q
}

// ApplyQuality puts nmbd's bot settings over q; a value that does not read is left out.
func ApplyQuality(vals map[string]string, q *Quality) {
	for _, name := range []string{keyOnLoss, keyOnLatency, keyLossPct, keyLatencyMs} {
		if v, ok := vals[name]; ok {
			applyQualityKey(q, name, v)
		}
	}
}

func applyQualityKey(q *Quality, name, v string) {
	switch name {
	case keyOnLoss, keyOnLatency:
		b, err := strconv.ParseBool(v)
		if err != nil {
			return
		}
		if name == keyOnLoss {
			q.OnLoss = b
		} else {
			q.OnLatency = b
		}
	case keyLossPct:
		if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 && f <= 100 {
			q.LossPct = f
		}
	case keyLatencyMs:
		if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 1 && f <= 60000 {
			q.LatencyMs = f
		}
	}
}

// qualityTextsOf are the alert texts of language (English when it has none).
func qualityTextsOf(language string) map[string]string {
	var all map[string]map[string]string
	if json.Unmarshal(qualityTexts, &all) != nil {
		return nil
	}
	if t := all[language]; t != nil {
		return t
	}
	return all["en"]
}

// qualityText is one message: the box's name and values this program made (numbers, a time).
func qualityText(t map[string]string, name string, n qualityNote) string {
	return strings.NewReplacer("{name}", name, "{value}", n.value, "{limit}", n.limit, "{time}", n.label).Replace(t[n.key])
}

// qualityLoop asks nmbd's record every qualityEvery and sends the alerts to every listed chat.
func qualityLoop(ctx context.Context, d Deps, send *Paced) {
	if d.Details == nil || !d.Quality.Any() {
		return
	}
	texts := qualityTextsOf(d.Settings.Language)
	w := &qualityWatch{q: d.Quality}
	base := d.Clock.Mono()
	tick := time.NewTicker(qualityEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		ask, cancel := context.WithTimeout(ctx, qualityAskLimit)
		details, ok := d.Details(ask)
		cancel()
		if !ok {
			continue
		}
		for _, n := range w.observe(details, d.Clock.Mono().Sub(base)) {
			d.Log.Emit(bot.LevelInfo, EventQuality, bot.Code("change", n.key))
			for _, id := range d.Settings.ChatIDs {
				send.SendMessage(ctx, id, qualityText(texts, d.Settings.Name, n))
			}
		}
	}
}
