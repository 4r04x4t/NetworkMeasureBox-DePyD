//go:build !router

// Package botact is the Telegram bot's page of the general build (package BOT-WEB): nmbd (no
// right) writes one small request file, and for a new token a second file holding only the token
// (0600, nmbd's); the root helper nmb-botact-apply reads both as untrusted input, deletes the
// token file at once, and does only the fixed things below: the fixed nmb-bot verbs
// (--set-secret with the lines on standard input, --pair, --check) and a start or stop of
// nmb-bot.service. It publishes the results and the bot's status, never a secret, in its own
// folder for nmbd to read.
package botact

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"

	"nmb/internal/bot/secret"
)

// Actions. Every other word is refused.
const (
	ActStatus = "status"
	ActSave   = "save"
	ActPair   = "pair"
	ActTest   = "test"
	ActStart  = "start"
	ActStop   = "stop"
)

// Actions is the closed list.
func Actions() []string { return []string{ActStatus, ActSave, ActPair, ActTest, ActStart, ActStop} }

// Bounds.
const (
	WantMax = 512
	// MaxAgeS: a request older than this (or this far ahead) is stale and not done.
	MaxAgeS = 120
	// TokenMax bounds the token file; a Telegram token is about 46 bytes.
	TokenMax = 256
	// ErrorMax bounds the last error line published from the bot's log.
	ErrorMax = 200
)

// Want is the request nmbd writes. Token true: the token file accompanies a save.
type Want struct {
	Action      string `json:"action"`
	ID          string `json:"id"`
	At          int64  `json:"at"`
	Token       bool   `json:"token,omitempty"`
	Language    string `json:"language,omitempty"`
	Name        string `json:"name,omitempty"`
	NotifySpeed string `json:"notify_speed,omitempty"`
}

// ErrWant is any request that is not exactly the closed form.
var ErrWant = errors.New("botact: request refused")

// ParseWant reads the request strictly: at most WantMax bytes, one object, known members only,
// a 16-hex id, a known action and only the members that action takes, each by the bot's rule.
func ParseWant(b []byte) (Want, error) {
	if len(b) > WantMax {
		return Want{}, ErrWant
	}
	d := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(b)))
	d.DisallowUnknownFields()
	var w Want
	if d.Decode(&w) != nil || d.More() || !IDOK(w.ID) || w.At <= 0 || !w.argsOK() {
		return Want{}, ErrWant
	}
	return w, nil
}

func (w Want) argsOK() bool {
	switch w.Action {
	case ActSave:
		return FieldsOK(w.Language, w.Name, w.NotifySpeed)
	case ActStatus, ActPair, ActTest, ActStart, ActStop:
		return !w.Token && w.Language == "" && w.Name == "" && w.NotifySpeed == ""
	}
	return false
}

// FieldsOK checks the plain settings of a save by the bot's own rules (internal/bot/secret).
func FieldsOK(language, name, notify string) bool {
	return slices.Contains(secret.Languages(), language) && secret.ValidName(name) &&
		slices.Contains([]string{secret.NotifyAll, secret.NotifyFailed, secret.NotifyNone}, notify)
}

// IDOK reports 16 lower-case hex digits.
func IDOK(id string) bool {
	if len(id) != 16 {
		return false
	}
	for i := range len(id) {
		if c := id[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Outcomes and reasons. States are words; the page translates them.
const (
	OutOK      = "ok"
	OutRefused = "refused"
	OutStale   = "stale"
	OutFailed  = "failed"

	ReasonTooOld     = "too_old"
	ReasonNoToken    = "no_token"
	ReasonBadToken   = "bad_token"
	ReasonNoMessage  = "no_message"
	ReasonChatsFull  = "chats_full"
	ReasonNoChats    = "no_chats"
	ReasonNotInstall = "not_installed"
	ReasonFailed     = "action_failed"
)

// Result is what the helper publishes for one action (result.json, 0644). Never a token, never
// a chat id: counts only.
type Result struct {
	ID      string `json:"id"`
	Action  string `json:"action"`
	Done    int64  `json:"done"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
	Added   int    `json:"added,omitempty"` // pair: chats added
	Sent    int    `json:"sent,omitempty"`  // test: chats that took the message
	Of      int    `json:"of,omitempty"`    // test: chats listed
}

// Status is the bot's state as the helper reads it (status.json, 0644). Absent members were
// not read.
type Status struct {
	Done        int64  `json:"done"`
	Installed   bool   `json:"installed"`
	Active      string `json:"active,omitempty"` // systemd's ActiveState word
	TokenSet    bool   `json:"token_set"`
	Chats       int    `json:"chats"`
	Configured  bool   `json:"configured"` // a token and at least one chat
	Language    string `json:"language,omitempty"`
	Name        string `json:"name,omitempty"`
	NotifySpeed string `json:"notify_speed,omitempty"`
	LastError   string `json:"last_error,omitempty"`
	LastErrorUS int64  `json:"last_error_us,omitempty"`
}
