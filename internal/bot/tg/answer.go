package tg

import "strings"

// Update is what the reader keeps of one update (brief 5.6): numbers and one code, never a
// text a person wrote, a name or a title.
type Update struct {
	ID int64
	// Message says that the update has a message member with a chat and a date.
	Message   bool
	Date      int64
	ChatID    int64
	ChatType  string // "private", "group", "supergroup", "channel"; "" when it is another text
	HasFrom   bool
	FromID    int64
	FromIsBot bool
}

// maxUpdates bounds the updates kept of one answer (getUpdates is asked for at most 20).
const maxUpdates = 100

// Bounds of retry_after in seconds (brief 5.6): outside them the member is ignored.
const (
	minRetryAfter = 1
	maxRetryAfter = 3600
)

// answer is what is kept of a response body.
type answer struct {
	ok, hasOK  bool
	errorCode  int64
	retryAfter int64 // seconds; 0: none or out of bounds
	updates    []Update
	seen       []seen // per update: which members were there
}

// seen notes which members of the current update were present.
type seen struct{ id, date, chat, chatType bool }

// chatTypes are the values of chat.type (Bot API: Chat).
func chatTypes() []string { return []string{"private", "group", "supergroup", "channel"} }

// parseAnswer reads a response body. Unknown members are skipped; a kept member of the wrong
// type, a nesting too deep, a number outside int64 or more than maxUpdates updates is an error.
func parseAnswer(body []byte) (answer, error) {
	a := &answer{}
	if err := walk(body, a); err != nil {
		return answer{}, err
	}
	if !a.hasOK {
		return answer{}, errJSON
	}
	for i := range a.updates {
		s := a.seen[i]
		if !s.id {
			return answer{}, errJSON
		}
		a.updates[i].Message = s.date && s.chat && s.chatType
	}
	a.seen = nil
	return *a, nil
}

// element starts a new update at each element of the top-level result array.
func (a *answer) element(path []string) {
	if len(path) == 2 && path[0] == "result" {
		a.updates = append(a.updates, Update{})
		a.seen = append(a.seen, seen{})
	}
}

// value takes the members of brief 5.6 and skips every other.
func (a *answer) value(path []string, v scalar) error {
	if len(a.updates) > maxUpdates {
		return errJSON
	}
	switch key := strings.Join(path, "."); key {
	case "ok":
		a.ok, a.hasOK = v.b, true
		return want(v, kindBool)
	case "error_code":
		a.errorCode = v.n
		return want(v, kindInt)
	case "parameters.retry_after":
		if v.n >= minRetryAfter && v.n <= maxRetryAfter {
			a.retryAfter = v.n
		}
		return want(v, kindInt)
	default:
		if rest, ok := strings.CutPrefix(key, "result.[]."); ok && len(a.updates) > 0 {
			return a.member(rest, v)
		}
	}
	return nil
}

// member takes one member of the current update.
func (a *answer) member(name string, v scalar) error {
	u, s := &a.updates[len(a.updates)-1], &a.seen[len(a.seen)-1]
	switch name {
	case "update_id":
		u.ID, s.id = v.n, true
		return want(v, kindInt)
	case "message.date":
		u.Date, s.date = v.n, true
		return want(v, kindInt)
	case "message.chat.id":
		u.ChatID, s.chat = v.n, true
		return want(v, kindInt)
	case "message.chat.type":
		s.chatType = true
		for _, t := range chatTypes() {
			if v.text == t && !v.cut {
				u.ChatType = t // the constant, not the answer's bytes
			}
		}
		return want(v, kindText)
	case "message.from.id":
		u.FromID, u.HasFrom = v.n, true
		return want(v, kindInt)
	case "message.from.is_bot":
		u.FromIsBot = v.b
		return want(v, kindBool)
	}
	return nil
}

// want refuses a kept member of another type.
func want(v scalar, k kind) error {
	if v.kind != k {
		return errJSON
	}
	return nil
}
