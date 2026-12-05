//go:build !router

package fulld

import (
	"maps"
	"testing"
)

// The bot settings file: only bot keys with valid values are read (a hand-edited line cannot
// hand the bot a bad value).
func TestParseBotConf(t *testing.T) {
	got := parseBotConf([]byte("telegram.summary_hour = 7\ntelegram.token = 123:abc\ntelegram.name = <x>\n" +
		"telegram.language = hu\ngarbage\ntelegram.daily_report = true\n"))
	want := map[string]string{"telegram.summary_hour": "7", "telegram.language": "hu", "telegram.daily_report": "true"}
	if !maps.Equal(got, want) {
		t.Fatalf("%v", got)
	}
}
