package secret

import (
	"bytes"
	"slices"
	"testing"
	"unicode/utf8"

	"nmb/internal/bot/bottest"
)

// outside names the rule of brief D2 that taken settings break, or "".
func outside(data []byte, s Settings) string {
	name := utf8.RuneCountInString(s.Name)
	switch {
	case len(data) > MaxBytes:
		return "size"
	case !s.Token.Set() || !tokenForm(s.Token.AppendPath(nil)):
		return "token"
	case len(s.ChatIDs) > maxChatIDs || slices.Min(append([]int64{1}, s.ChatIDs...)) < 1 || slices.Max(append([]int64{1}, s.ChatIDs...)) > maxChatID:
		return "chat ids"
	case !slices.Contains(Languages(), s.Language):
		return "language"
	case name < 1 || name > maxNameRunes || bytes.ContainsAny([]byte(s.Name), "\n<>&/\\\"'"):
		return "name"
	case !slices.Contains([]string{NotifyAll, NotifyFailed, NotifyNone}, s.NotifySpeed):
		return "notify_speed"
	}
	return ""
}

// FuzzSecretFile: the parser never panics, and what it takes is inside every rule of brief D2.
func FuzzSecretFile(f *testing.F) {
	f.Add([]byte(bottest.SecretFile("chat_ids = 4242,4243", "language = de", "name = box", "notify_speed = all")))
	f.Add([]byte("token = 1:x\n"))
	f.Add([]byte("chat_ids = 99999999999999999999\n=\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		s, why := Parse(data)
		if why != "" {
			if s.Token.Set() || s.ChatIDs != nil {
				t.Fatalf("refused (%s) with settings", why)
			}
			return
		}
		if rule := outside(data, s); rule != "" {
			t.Fatalf("taken outside the rule of %s", rule)
		}
	})
}
