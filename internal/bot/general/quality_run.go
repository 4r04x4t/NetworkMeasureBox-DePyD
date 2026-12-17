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
	"nmb/internal/clock"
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
	keyJitterMs     = "telegram.alert_jitter_threshold_ms"
	qualityEvery    = 20 * time.Second
	qualityAskLimit = 10 * time.Second
	// EventQuality is the log event of a loss or latency message (kind and change, no value).
	EventQuality = "bot_quality_alert"
)

// DefaultQuality is the alerts as keys.json's defaults give them.
func DefaultQuality() Quality {
	q := Quality{OnFailover: true, OnHealth: true}
	keys := schema.Load()
	for _, name := range []string{keyOnLoss, keyOnLatency, keyLossPct, keyLatencyMs, keyJitterMs, keyOnFlood} {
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
	for _, name := range []string{keyOnLoss, keyOnLatency, keyLossPct, keyLatencyMs, keyJitterMs, keyOnFlood} {
		if v, ok := vals[name]; ok {
			applyQualityKey(q, name, v)
		}
	}
}

func applyQualityKey(q *Quality, name, v string) {
	switch name {
	case keyOnLoss, keyOnLatency, keyOnFlood:
		b, err := strconv.ParseBool(v)
		if err != nil {
			return
		}
		switch name {
		case keyOnLoss:
			q.OnLoss = b
		case keyOnLatency:
			q.OnLatency = b
		default:
			q.OnFlood = b
		}
	case keyLossPct:
		if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 && f <= 100 {
			q.LossPct = f
		}
	case keyLatencyMs, keyJitterMs:
		if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 1 && f <= 60000 {
			if name == keyJitterMs {
				q.JitterMs = f
			} else {
				q.LatencyMs = f
			}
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
	return strings.NewReplacer("{name}", name, "{value}", n.value, "{limit}", n.limit, "{time}", n.label,
		"{primary}", n.primary, "{active}", n.active).Replace(t[n.key])
}

type qualityState struct {
	w  qualityWatch
	fw floodWatch
	fo failoverWatch
	hm healthMonitors
}

func (s *qualityState) step(ctx context.Context, d Deps, base clock.Mono) []qualityNote {
	var details []byte
	var ok bool
	if d.Details != nil {
		ask, cancel := d.Clock.WithTimeout(ctx, qualityAskLimit)
		details, ok = d.Details(ask)
		cancel()
	}
	now := d.Clock.Mono().Sub(base)
	var notes []qualityNote
	if ok {
		notes = append(notes, s.w.observe(details, now)...)
		if d.Quality.OnFlood {
			notes = append(notes, s.fw.observe(details, now)...)
		}
		if d.Quality.OnFailover {
			notes = append(notes, s.fo.observe(details)...)
		}
	}
	if d.Quality.OnHealth {
		notes = append(notes, s.hm.observe(ctx, d, details, ok, now)...)
	}
	return notes
}

// qualityLoop asks nmbd's record every qualityEvery and sends the alerts to every listed chat.
func qualityLoop(ctx context.Context, d Deps, send *Paced) {
	if !d.Quality.Any() || (d.Details == nil && d.Health == nil && d.Services == nil) {
		return
	}
	texts := qualityTextsOf(d.Settings.Language)
	st := &qualityState{w: qualityWatch{q: d.Quality}}
	base := d.Clock.Mono()
	tick := d.Clock.NewTicker(qualityEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C():
		}
		for _, n := range st.step(ctx, d, base) {
			d.Log.Emit(bot.LevelInfo, EventQuality, bot.Code("change", n.key))
			for _, id := range d.Settings.ChatIDs {
				send.SendMessage(ctx, id, qualityText(texts, d.Settings.Name, n))
			}
		}
	}
}
