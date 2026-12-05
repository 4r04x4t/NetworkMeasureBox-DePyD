package tgapi

import (
	"encoding/json"
	"errors"
)

// maxSafeID is the largest id Telegram gives (52 significant bits; brief S-11 4.1 point 6).
const maxSafeID = 1<<53 - 1

// Update is one update as the bot reads it: a message or a button press (callback query), only
// the members the access check and the dispatcher use. Every other member is ignored.
type Update struct {
	ID       int64     `json:"update_id"`
	Message  *Message  `json:"message"`
	Callback *Callback `json:"callback_query"`
}

// Callback is a press of an inline button: who pressed it, the message the button was on (its
// chat), and the button's data (one of the bot's own command texts, at most 64 bytes).
type Callback struct {
	ID      string   `json:"id"`
	From    *User    `json:"from"`
	Message *Message `json:"message"`
	Data    string   `json:"data"`
}

// maxCallbackID bounds a callback's id (Telegram's are short decimal strings).
const maxCallbackID = 64

// Message is the part of a message the bot reads.
type Message struct {
	ID   int64  `json:"message_id"`
	Date int64  `json:"date"`
	Chat Chat   `json:"chat"`
	From *User  `json:"from"`
	Text string `json:"text"`
	// Present when the message was sent on behalf of a chat, through another bot or forwarded:
	// such a message carries a "from" that is not the person's (brief S-11 4.4 point 1).
	SenderChat      json.RawMessage `json:"sender_chat"`
	ViaBot          json.RawMessage `json:"via_bot"`
	ForwardOrigin   json.RawMessage `json:"forward_origin"`
	AutomaticForwad bool            `json:"is_automatic_forward"`
}

// Chat is a message's chat.
type Chat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

// User is a message's sender.
type User struct {
	ID           int64  `json:"id"`
	IsBot        bool   `json:"is_bot"`
	LanguageCode string `json:"language_code"`
}

// Relayed reports whether the message came on behalf of a chat, through a bot, or as a forward.
func (m *Message) Relayed() bool {
	return len(m.SenderChat) > 0 || len(m.ViaBot) > 0 || len(m.ForwardOrigin) > 0 || m.AutomaticForwad
}

var errBadUpdate = errors.New("tgapi: update out of range")

// decodeUpdates decodes getUpdates' result and checks the ids' ranges; an update id must grow.
func decodeUpdates(raw json.RawMessage) ([]Update, error) {
	var ups []Update
	if err := json.Unmarshal(raw, &ups); err != nil {
		return nil, err
	}
	last := int64(-1)
	for _, u := range ups {
		if u.ID < 0 || u.ID > maxSafeID || u.ID <= last {
			return nil, errBadUpdate
		}
		if u.Callback != nil && (len(u.Callback.ID) == 0 || len(u.Callback.ID) > maxCallbackID) {
			return nil, errBadUpdate
		}
		last = u.ID
	}
	return ups, nil
}
