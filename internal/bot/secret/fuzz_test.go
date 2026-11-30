package secret

import (
	"bytes"
	"slices"
	"testing"
	"unicode/utf8"

	"nmb/internal/bot/bottest"
)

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
		if len(data) > MaxBytes || !s.Token.Set() || !tokenForm(s.Token.AppendPath(nil)) || len(s.ChatIDs) > maxChatIDs {
			t.Fatalf("taken outside the rules: %d bytes, %d ids", len(data), len(s.ChatIDs))
		}
		for _, id := range s.ChatIDs {
			if id < 1 || id > maxChatID {
				t.Fatalf("chat id %d", id)
			}
		}
		if !slices.Contains(Languages(), s.Language) || utf8.RuneCountInString(s.Name) < 1 || utf8.RuneCountInString(s.Name) > maxNameRunes ||
			bytes.ContainsAny([]byte(s.Name), "\n<>&/\\\"'") {
			t.Fatalf("language %q name %q", s.Language, s.Name)
		}
		if !slices.Contains([]string{NotifyAll, NotifyFailed, NotifyNone}, s.NotifySpeed) {
			t.Fatalf("notify %q", s.NotifySpeed)
		}
	})
}
