//go:build !router

package general

import (
	"testing"

	"nmb/internal/bot/secret"
)

// nmbd's bot settings win over bot-secret and nmb.conf; a value the bot refuses is left out.
func TestApplyBotSettings(t *testing.T) {
	set := secret.Settings{Language: "en", Name: "NMB", NotifySpeed: secret.NotifyAll}
	hour, daily := 8, false
	Apply(map[string]string{"telegram.language": "de", "telegram.name": "Box 1", "telegram.notify_speed": "none",
		"telegram.summary_hour": "21", "telegram.daily_report": "true"}, &set, &hour, &daily)
	if set.Language != "de" || set.Name != "Box 1" || set.NotifySpeed != "none" || hour != 21 || !daily {
		t.Fatalf("%+v %d %v", set, hour, daily)
	}
	Apply(map[string]string{"telegram.language": "xx", "telegram.name": "<b>", "telegram.summary_hour": "30"}, &set, &hour, &daily)
	if set.Language != "de" || set.Name != "Box 1" || hour != 21 {
		t.Fatalf("bad values taken: %+v %d", set, hour)
	}
}
