//go:build !router

package botact

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
	"time"

	"nmb/internal/bot/secret"
)

// System is what the helper does on the machine; the real one is Machine, tests use a fake.
type System interface {
	Loaded() bool
	Active() string
	Start() error
	Stop() error
	Restart() error
	// SetSecret runs nmb-bot --set-secret with lines on its standard input.
	SetSecret(lines []byte) error
	// Pair runs nmb-bot --pair-code with the code on its standard input and gives its output:
	// only the private senders of exactly that code.
	Pair(code string) ([]byte, error)
	// Check runs nmb-bot --check and gives its standard output.
	Check() ([]byte, error)
	// CheckToken asks Telegram about a token: TokenGood, TokenRefused or TokenUnknown.
	CheckToken(tok []byte) string
	// Secret reads the stored secret file (root's); the caller wipes the token.
	Secret() (secret.Settings, secret.Reason)
	// Token reads the token file nmbd staged and deletes it; DropToken deletes it unread.
	Token() ([]byte, secret.Reason)
	DropToken()
	LastError() (string, int64)
}

// Store keeps the helper's files.
type Store interface {
	LastID() string
	SetLastID(id string) error
	Save(r Result) error
	SaveStatus(s Status) error
	// Pending is the chat that sent the owner's code (ok false: none); root's own file, 0600.
	Pending() (Pending, bool)
	SetPending(p Pending) error
	DropPending()
}

// Pending is a chat that sent the owner's pairing code and waits for the owner's confirmation
// until Until. It stays in the helper's own folder; the page sees only its last 4 digits.
type Pending struct {
	ID    int64 `json:"id"`
	Seen  int64 `json:"seen"`
	Until int64 `json:"until"`
}

// Pairing waits for the owner's message: PairTries looks, PairGap apart.
const (
	PairTries = 20
	PairGap   = 3 * time.Second
	// PairWindow bounds the whole wait, however slow each look is.
	PairWindow = 90
	// pairSlack: a message up to this many seconds before the request is still the owner's.
	pairSlack = 10
	unit      = "nmb-bot.service"
	active    = "active"
)

// Applier handles one request.
type Applier struct {
	Sys   System
	Store Store
	Now   func() int64
	Sleep func(time.Duration)
}

// Run handles the request bytes and refreshes the status. A request already handled (same id)
// is not done again; the token file never outlives the run.
func (a *Applier) Run(b []byte) (Result, bool) {
	defer a.Sys.DropToken()
	if b == nil {
		return Result{}, false
	}
	w, err := ParseWant(b)
	if err != nil || w.ID == a.Store.LastID() {
		return Result{}, false
	}
	if err := a.Store.SetLastID(w.ID); err != nil {
		return Result{}, false // fail closed: without the record a re-trigger could repeat it
	}
	r := Result{ID: w.ID, Action: w.Action, Outcome: OutOK}
	if now := a.Now(); now-w.At > MaxAgeS || w.At-now > MaxAgeS {
		r.Outcome, r.Reason = OutStale, ReasonTooOld
	} else {
		a.do(w, &r)
	}
	r.Done = a.Now()
	_ = a.Store.SaveStatus(a.Status())
	_ = a.Store.Save(r)
	return r, true
}

func (a *Applier) do(w Want, r *Result) {
	var err error
	switch w.Action {
	case ActSave:
		err = a.save(w, r)
	case ActPair:
		err = a.pair(w, r)
	case ActTest:
		err = a.test(r)
	case ActStart:
		err = a.start(r)
	case ActStop:
		err = a.Sys.Stop()
	case ActConfirm:
		err = a.confirm(r)
	case ActRemove:
		err = a.remove(w, r)
	}
	if err != nil {
		r.Outcome, r.Reason = OutFailed, ReasonFailed
	}
}

func refuse(r *Result, reason string) error {
	r.Outcome, r.Reason = OutRefused, reason
	return nil
}

// Status reads the bot's state: never the token, never a chat id.
func (a *Applier) Status() Status {
	s := Status{Done: a.Now(), Installed: a.Sys.Loaded()}
	if s.Installed {
		s.Active = a.Sys.Active()
	}
	set, why := a.Sys.Secret()
	defer set.Token.Wipe()
	if why == "" {
		s.TokenSet, s.Chats, s.Configured = true, len(set.ChatIDs), set.Usable() == ""
		for i, id := range set.ChatIDs {
			s.Paired = append(s.Paired, Paired{Slot: i, Tail: Tail(id)})
		}
		s.Language, s.Name, s.NotifySpeed = set.Language, set.Name, set.NotifySpeed
	}
	if p, ok := a.Store.Pending(); ok && p.Until >= s.Done {
		s.Pending = &PendingView{Tail: Tail(p.ID), Seen: p.Seen, Until: p.Until}
	}
	s.LastError, s.LastErrorUS = a.Sys.LastError()
	return s
}

// save hands nmb-bot --set-secret the token (when one came) and the plain settings, then
// restarts a running bot so that it reads them.
func (a *Applier) save(w Want, r *Result) error {
	var lines bytes.Buffer
	defer func() { clear(lines.Bytes()) }()
	if w.Token {
		tok, why := a.Sys.Token()
		defer clear(tok)
		if why != "" {
			return refuse(r, ReasonNoToken)
		}
		t, ok := secret.NewToken(tok)
		t.Wipe()
		if !ok || a.Sys.CheckToken(tok) == TokenRefused {
			return refuse(r, ReasonBadToken)
		}
		lines.WriteString("token = ")
		lines.Write(tok)
		lines.WriteByte('\n')
	} else if !a.hasSecret() {
		return refuse(r, ReasonNoToken)
	}
	lines.WriteString("language = " + w.Language + "\nname = " + w.Name + "\nnotify_speed = " + w.NotifySpeed + "\n")
	if err := a.Sys.SetSecret(lines.Bytes()); err != nil {
		return err
	}
	if a.Sys.Active() == active {
		return a.Sys.Restart()
	}
	return nil
}

func (a *Applier) hasSecret() bool {
	set, why := a.Sys.Secret()
	set.Token.Wipe()
	return why == ""
}

// pair stops the bot (one reader of Telegram's updates at a time) and looks for exactly one
// private chat, not listed, that sent the owner's one-time code after it was made. It is not
// added: it waits for the owner's confirmation (ActConfirm) until the code's end. A chat that
// writes without the code is never taken (package BOT-LIVE; the old pairing took any sender).
func (a *Applier) pair(w Want, r *Result) error {
	set, why := a.Sys.Secret()
	set.Token.Wipe()
	if why != "" {
		return refuse(r, ReasonNoToken)
	}
	if len(set.ChatIDs) >= MaxChats {
		return refuse(r, ReasonChatsFull)
	}
	a.Store.DropPending()
	if a.Sys.Active() == active {
		if err := a.Sys.Stop(); err != nil {
			return err
		}
	}
	id, found := a.lookForChat(w, set.ChatIDs)
	if found {
		if err := a.Store.SetPending(Pending{ID: id, Seen: a.Now(), Until: w.At + CodeLife}); err != nil {
			return err
		}
		r.Pending = true
	} else {
		r.Reason, r.Outcome = ReasonNoMessage, OutRefused
	}
	if len(set.ChatIDs) > 0 {
		return a.Sys.Start()
	}
	return nil
}

// confirm adds the pending chat while its code lasts, then restarts the bot.
func (a *Applier) confirm(r *Result) error {
	p, ok := a.Store.Pending()
	a.Store.DropPending()
	if !ok || a.Now() > p.Until {
		return refuse(r, ReasonNoPending)
	}
	set, why := a.Sys.Secret()
	set.Token.Wipe()
	switch {
	case why != "":
		return refuse(r, ReasonNoToken)
	case len(set.ChatIDs) >= MaxChats:
		return refuse(r, ReasonChatsFull)
	case slices.Contains(set.ChatIDs, p.ID):
		return nil
	}
	ids := append(slices.Clone(set.ChatIDs), p.ID)
	if err := a.Sys.SetSecret([]byte("chat_ids = " + joinIDs(ids) + "\n")); err != nil {
		return err
	}
	r.Added = 1
	return a.Sys.Restart()
}

// remove takes the chat at Slot off the list when its last digits are Tail (the list the page
// showed); the last chat stays (the secret file needs one: stop the bot instead).
func (a *Applier) remove(w Want, r *Result) error {
	set, why := a.Sys.Secret()
	set.Token.Wipe()
	switch {
	case why != "":
		return refuse(r, ReasonNoToken)
	case w.Slot >= len(set.ChatIDs) || Tail(set.ChatIDs[w.Slot]) != w.Tail:
		return refuse(r, ReasonNoSuchChat)
	case len(set.ChatIDs) == 1:
		return refuse(r, ReasonLastChat)
	}
	ids := slices.Delete(slices.Clone(set.ChatIDs), w.Slot, w.Slot+1)
	if err := a.Sys.SetSecret([]byte("chat_ids = " + joinIDs(ids) + "\n")); err != nil {
		return err
	}
	if a.Sys.Active() == active {
		return a.Sys.Restart()
	}
	return nil
}

// lookForChat waits for exactly one private sender, not listed, of the owner's code who wrote after
// the request (two are refused: the code reached someone else too).
func (a *Applier) lookForChat(w Want, listed []int64) (int64, bool) {
	start := a.Now()
	for i := range PairTries {
		if a.Now()-start > PairWindow {
			break
		}
		if i > 0 {
			a.Sleep(PairGap)
		}
		out, err := a.Sys.Pair(w.Code)
		if err != nil {
			continue
		}
		if id, ok := NewChat(out, listed, a.Now()-w.At+pairSlack); ok {
			return id, true
		}
	}
	return 0, false
}

func (a *Applier) test(r *Result) error {
	set, why := a.Sys.Secret()
	set.Token.Wipe()
	switch {
	case why != "":
		return refuse(r, ReasonNoToken)
	case len(set.ChatIDs) == 0:
		return refuse(r, ReasonNoChats)
	}
	out, err := a.Sys.Check()
	r.Sent, r.Of = ParseSent(out)
	if err != nil || r.Of == 0 || r.Sent != r.Of {
		r.Outcome, r.Reason = OutFailed, ReasonFailed
	}
	return nil
}

func (a *Applier) start(r *Result) error {
	if !a.Sys.Loaded() {
		return refuse(r, ReasonNotInstall)
	}
	set, why := a.Sys.Secret()
	set.Token.Wipe()
	switch {
	case why != "":
		return refuse(r, ReasonNoToken)
	case len(set.ChatIDs) == 0:
		return refuse(r, ReasonNoChats)
	}
	return a.Sys.Start()
}

// Telegram's word on a token (nmb-bot --check-token). Unknown (Telegram not reached) does not
// refuse the save: the bot asks again when it starts.
const (
	TokenGood    = "good"
	TokenRefused = "refused"
	TokenUnknown = "unknown"
)

// TokenVerdict reads nmb-bot --check-token's one line: "token ok" or "token refused"; anything
// else, or no line, is unknown.
func TokenVerdict(out []byte, _ error) string {
	switch strings.TrimSpace(string(out)) {
	case "token ok":
		return TokenGood
	case "token refused":
		return TokenRefused
	}
	return TokenUnknown
}

// MaxChats is the secret file's limit of chat ids.
const MaxChats = 4

func joinIDs(ids []int64) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return strings.Join(parts, ",")
}

// NewChat reads nmb-bot --pair's lines ("id <n>[ seen <s> s ago][ (listed)]") and gives the one
// id that is not listed and wrote at most maxAge seconds ago; none or more than one such id is no
// answer. Any other line is skipped; the output is untrusted.
func NewChat(out []byte, listed []int64, maxAge int64) (int64, bool) {
	var found []int64
	for _, line := range strings.Split(string(out), "\n") {
		id, ok := pairLine(line, maxAge)
		if ok && !slices.Contains(listed, id) && !slices.Contains(found, id) {
			found = append(found, id)
		}
	}
	if len(found) != 1 {
		return 0, false
	}
	return found[0], true
}

// pairLine reads "id <n> seen <s> s ago" with an id that fits a float and an age at most maxAge;
// a line without an age (too old) or with "(listed)" is not taken.
func pairLine(line string, maxAge int64) (int64, bool) {
	f := strings.Fields(line)
	if len(f) != 6 || f[0] != "id" || f[2] != "seen" || f[4] != "s" || f[5] != "ago" {
		return 0, false
	}
	id, err1 := strconv.ParseInt(f[1], 10, 64)
	age, err2 := strconv.ParseInt(f[3], 10, 64)
	return id, err1 == nil && err2 == nil && id > 0 && id <= 1<<53-1 && age >= 0 && age <= maxAge
}

// ParseSent reads nmb-bot --check's "sent <n> of <m>"; 0, 0 without it.
func ParseSent(out []byte) (int, int) {
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) != 4 || f[0] != "sent" || f[2] != "of" {
			continue
		}
		n, err1 := strconv.Atoi(f[1])
		m, err2 := strconv.Atoi(f[3])
		if err1 == nil && err2 == nil && n >= 0 && m >= n && m <= MaxChats {
			return n, m
		}
	}
	return 0, 0
}
