package secret

import (
	"bytes"
	"slices"
	"strconv"
	"unicode"
	"unicode/utf8"
)

// Reason says why a secret file or its input is refused: a code, never a value of the file.
type Reason string

// The reasons.
const (
	ReasonMissing      Reason = "missing"
	ReasonNotRegular   Reason = "not_regular"
	ReasonWrongOwner   Reason = "wrong_owner"
	ReasonMode         Reason = "mode"
	ReasonOversized    Reason = "oversized"
	ReasonIO           Reason = "io"
	ReasonBadLine      Reason = "bad_line"
	ReasonUnknownKey   Reason = "unknown_key"
	ReasonDuplicateKey Reason = "duplicate_key"
	ReasonBadToken     Reason = "bad_token"
	ReasonBadChatIDs   Reason = "bad_chat_ids"
	ReasonBadLanguage  Reason = "bad_language"
	ReasonBadName      Reason = "bad_name"
	ReasonBadNotify    Reason = "bad_notify_speed"
	ReasonBadCommands  Reason = "bad_commands"
	ReasonNoToken      Reason = "no_token"
	ReasonNoChatIDs    Reason = "no_chat_ids"
	ReasonTerminal     Reason = "terminal"
	ReasonNotRoot      Reason = "not_root"
	ReasonWriteFailed  Reason = "write_failed"
)

// Limits and defaults of the file (brief D2).
const (
	// MaxBytes is the file's and the input's size limit.
	MaxBytes        = 512
	maxChatIDs      = 4
	maxChatID       = 1<<53 - 1
	maxNameRunes    = 24
	DefaultLanguage = "en"
	DefaultName     = "NMB"
)

// The values of notify_speed (brief Q4; the default is all).
const (
	NotifyAll    = "all"
	NotifyFailed = "failed"
	NotifyNone   = "none"
)

// Languages lists the language codes of the bot's texts (internal/bot/msg holds them all).
func Languages() []string {
	return []string{"en", "hu", "de", "fr", "uk", "es", "it", "pt", "pt_br", "ro", "zh"}
}

// Settings is the content of the file.
type Settings struct {
	Token Token
	// ChatIDs are the listed private chats (1 to 4 once paired; none before --pair).
	ChatIDs     []int64
	Language    string
	Name        string
	NotifySpeed string
}

// Usable says whether the bot can send with these settings: "" or the reason.
func (s Settings) Usable() Reason {
	switch {
	case !s.Token.Set():
		return ReasonNoToken
	case len(s.ChatIDs) == 0:
		return ReasonNoChatIDs
	}
	return ""
}

// setter takes one value of the file.
type setter func(s *Settings, value []byte) Reason

// keys is the closed table of the file's keys.
func keys() map[string]setter {
	return map[string]setter{
		"token":        setToken,
		"chat_ids":     setChatIDs,
		"language":     setLanguage,
		"name":         setName,
		"notify_speed": setNotify,
		"commands":     setCommands,
	}
}

// Parse reads the file's text strictly: lines "key = value", each key at most once, no other
// line but an empty one. The token is required; the chat ids are not (the owner learns them
// with --pair after the token is stored), and Usable says whether a bot can run.
func Parse(data []byte) (Settings, Reason) {
	s := Settings{Language: DefaultLanguage, Name: DefaultName, NotifySpeed: NotifyAll}
	if len(data) > MaxBytes {
		return Settings{}, ReasonOversized
	}
	if !utf8.Valid(data) || bytes.ContainsAny(data, "\x00\r") {
		return Settings{}, ReasonBadLine
	}
	table, seen := keys(), map[string]bool{}
	for _, line := range bytes.Split(data, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		key, value, ok := bytes.Cut(line, []byte("="))
		if !ok {
			return Settings{}, ReasonBadLine
		}
		name := string(bytes.TrimSpace(key))
		set, known := table[name]
		switch {
		case !known:
			return Settings{}, ReasonUnknownKey
		case seen[name]:
			return Settings{}, ReasonDuplicateKey
		}
		seen[name] = true
		if why := set(&s, bytes.TrimSpace(value)); why != "" {
			return Settings{}, why
		}
	}
	if !s.Token.Set() {
		return Settings{}, ReasonNoToken
	}
	return s, ""
}

func setToken(s *Settings, v []byte) Reason {
	t, ok := NewToken(v)
	if !ok {
		return ReasonBadToken
	}
	s.Token = t
	return ""
}

// setChatIDs: 1 to 4 ids parted by commas, each a decimal number 1..2^53-1 without sign or
// leading zero (private chats only, so positive), none twice.
func setChatIDs(s *Settings, v []byte) Reason {
	parts := bytes.Split(v, []byte(","))
	if len(parts) > maxChatIDs {
		return ReasonBadChatIDs
	}
	for _, p := range parts {
		p = bytes.TrimSpace(p)
		if len(p) == 0 || p[0] < '1' || p[0] > '9' {
			return ReasonBadChatIDs
		}
		id, err := strconv.ParseInt(string(p), 10, 64)
		if err != nil || id > maxChatID || slices.Contains(s.ChatIDs, id) {
			return ReasonBadChatIDs
		}
		s.ChatIDs = append(s.ChatIDs, id)
	}
	return ""
}

func setLanguage(s *Settings, v []byte) Reason {
	if !slices.Contains(Languages(), string(v)) {
		return ReasonBadLanguage
	}
	s.Language = string(v)
	return ""
}

// setName: 1 to 24 characters of letters, digits, space, "-" and "_".
func setName(s *Settings, v []byte) Reason {
	n := 0
	for _, r := range string(v) {
		n++
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == ' ' || r == '-' || r == '_') {
			return ReasonBadName
		}
	}
	if n == 0 || n > maxNameRunes {
		return ReasonBadName
	}
	s.Name = string(v)
	return ""
}

func setNotify(s *Settings, v []byte) Reason {
	if !slices.Contains([]string{NotifyAll, NotifyFailed, NotifyNone}, string(v)) {
		return ReasonBadNotify
	}
	s.NotifySpeed = string(v)
	return ""
}

// setCommands: the switch of step b (brief Q2). This build has no commands: false is taken,
// anything else, true included, is refused, so that a file cannot ask for what is not there.
func setCommands(_ *Settings, v []byte) Reason {
	if string(v) != "false" {
		return ReasonBadCommands
	}
	return ""
}

// ValidName reports whether s is a name the bot takes (setName's rule): 1-24 letters, digits,
// spaces, '-' or '_'. nmbd checks a name from the settings page with it (package BOTCONF).
func ValidName(s string) bool {
	var x Settings
	return setName(&x, []byte(s)) == ""
}
