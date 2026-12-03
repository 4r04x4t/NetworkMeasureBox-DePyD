//go:build !router

package general

import (
	"strconv"

	"nmb/internal/bot/secret"
)

// Apply puts nmbd's bot settings (package BOTCONF; keys of web/api/config.BotKeys, checked by
// nmbd) over those of bot-secret and root's nmb.conf. A value that is no longer valid here is
// left out (the bot's own checks stay the last word).
func Apply(vals map[string]string, set *secret.Settings, hour *int, daily *bool) {
	if v, ok := vals["telegram.language"]; ok && slicesContains(secret.Languages(), v) {
		set.Language = v
	}
	if v, ok := vals["telegram.name"]; ok && secret.ValidName(v) {
		set.Name = v
	}
	if v, ok := vals["telegram.notify_speed"]; ok && (v == secret.NotifyAll || v == secret.NotifyFailed || v == secret.NotifyNone) {
		set.NotifySpeed = v
	}
	if v, ok := vals["telegram.summary_hour"]; ok {
		if h, err := strconv.Atoi(v); err == nil && h >= 0 && h <= 23 {
			*hour = h
		}
	}
	if v, ok := vals["telegram.daily_report"]; ok {
		if b, err := strconv.ParseBool(v); err == nil {
			*daily = b
		}
	}
}

func slicesContains(xs []string, v string) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}
