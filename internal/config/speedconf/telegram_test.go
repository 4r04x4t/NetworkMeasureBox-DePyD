package speedconf

import (
	"fmt"
	"strings"
	"testing"

	"nmb/internal/config/schema"
)

// B-R24 (RT-BOT-1): the bot is off unless the file itself says enabled; a file that cannot be
// read or a value that is not a bool keeps it off.
func TestTelegramEnabledOnlyFromTheFile(t *testing.T) {
	cases := []struct {
		name, text string
		want       bool
		issue      string
	}{
		{"no file", "", false, ""},
		{"no section", "[iperf]\nenabled = yes\n", false, ""},
		{"section without the key", "[telegram]\nallowed_chat_ids = 4242\n", false, ""},
		{"[Telegram] is another section", "[Telegram]\nenabled = true\n", false, ""},
		{"true", "[telegram]\nenabled = true\n", true, ""},
		{"yes", "[telegram]\nEnabled: yes\n", true, ""},
		{"false", "[telegram]\nenabled = false\n", false, ""},
		{"not a bool", "[telegram]\nenabled = maybe\n", false, string(codeType)},
		{"the last counts", "[telegram]\nenabled = true\nenabled = no\n", false, CodeDuplicateKey},
		{"web alone does not switch it", "[web]\nenabled = true\n", false, ""},
	}
	for _, c := range cases {
		s := Read(confDir(t, c.text))
		if s.Telegram.Enabled != c.want {
			t.Errorf("%s: enabled %v, want %v", c.name, s.Telegram.Enabled, c.want)
		}
		got := ""
		for _, i := range s.Issues {
			if i.Section == telegramSection {
				got = i.Code
			}
		}
		if got != c.issue {
			t.Errorf("%s: issue %q, want %q (%v)", c.name, got, c.issue, s.Issues)
		}
	}
	src := confDir(t, "")
	writeConf(t, src.Folder, "[telegram]\nenabled = true\n", 0o666) // writable by others: unreadable
	if s := Read(src); s.State != StateUnreadable || s.Telegram.Enabled {
		t.Errorf("unreadable file: state %s enabled %v", s.State, s.Telegram.Enabled)
	}
}

// B-R03 (attack test 4, the reader's half): token and allowed_chat_ids in nmb.conf are seen by
// name only; no part of their values is in anything the reader returns.
func TestTelegramSecretKeysAreNamedNeverKept(t *testing.T) {
	const value = "marker-value-that-must-not-be-kept"
	for _, c := range []struct {
		text string
		want bool
	}{
		{"[telegram]\nenabled = true\n", false},
		{"[telegram]\ntoken = " + value + "\n", true},
		{"[telegram]\nTOKEN: " + value + "\n  " + value + "\n", true},
		{"[telegram]\nallowed_chat_ids = " + value + "\n", true},
		{"[telegram]\nlanguage = " + value + "\n", false},
		{"[web]\ntoken = " + value + "\n", false},
	} {
		s := Read(confDir(t, c.text))
		if s.Telegram.SecretKeys != c.want {
			t.Errorf("%q: SecretKeys %v, want %v", c.text, s.Telegram.SecretKeys, c.want)
		}
		if text := strings.ReplaceAll(strings.ReplaceAll(sprint(s), "\n", ""), " ", ""); strings.Contains(text, value) {
			t.Errorf("%q: the value is in the settings: %s", c.text, text)
		}
	}
}

// sprint is everything a read returns, as text.
func sprint(s Settings) string {
	lost := ""
	if s.Lost != nil {
		lost = fmt.Sprintf("%+v", *s.Lost)
	}
	return fmt.Sprintf("%+v %s", s, lost)
}

// The key this reader takes without its generated row is the schema's telegram.enabled, a bool
// whose default is false.
func TestTelegramKeyIsTheSchemas(t *testing.T) {
	k, ok := schema.Load().Lookup(telegramSection + "." + telegramKey)
	if !ok || k.Type != "bool" || k.Section != telegramSection || k.Key != telegramKey {
		t.Fatalf("schema row %+v %v", k, ok)
	}
	if text, _ := k.Effective(); text != "false" {
		t.Errorf("the schema's default is %q", text)
	}
	for _, name := range []string{"token", "allowed_chat_ids"} {
		if _, ok := schema.Load().Lookup(telegramSection + "." + name); !ok || !telegramSecretKey(name) {
			t.Errorf("%s is not a schema key named as secret", name)
		}
	}
}
