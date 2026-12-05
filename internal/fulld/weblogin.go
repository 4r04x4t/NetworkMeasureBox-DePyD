//go:build !router

package fulld

import (
	"bytes"
	"encoding/json"
	"io"
	"path/filepath"
	"time"

	"nmb/internal/web/login"
)

// The general build's web login state for the box's owner (package S-01h, brief D3, D5(c)):
// where the daemon's own login file is, the status field web_login and the hourly journal
// notice while the factory default admin/admin is active. The router build does not compile
// this package.

// ownLoginName is the daemon's own login file in its state folder (D1), written by
// sys.credentials as the daemon's user with mode 0600.
const ownLoginName = "web-login"

// The values of web_login: the source, or "refused:<reason>".
const (
	WebLoginDefault = string(login.SourceDefault)
	WebLoginOwn     = string(login.SourceOwn)
	WebLoginRoot    = string(login.SourceRoot)
	webLoginRefused = "refused:"
)

// NoticeDefaultLogin is the journal event while the default is active (D5(c)).
const (
	NoticeDefaultLogin = "web_default_login"
	NoticeDefaultMsg   = "web login is the factory default admin/admin: change it at the first login"
	noticeEvery        = time.Hour
)

// OwnWebLogin is the daemon's own login file (/var/lib/nmbd/web-login).
func (p Places) OwnWebLogin() string { return filepath.Join(p.StateRoot, folderName, ownLoginName) }

// OwnLoginOwner is who must own the own file: the daemon's user and group.
func (p Places) OwnLoginOwner() login.Owner { return login.Owner{UID: int(p.UID), GID: int(p.GID)} }

// WebLoginState is the status field web_login: default, own, root or refused:<reason>. Without a
// known daemon user the own file cannot be judged: refused with System's reason.
func (p Places) WebLoginState() string {
	if !p.Known {
		reason := p.Reason
		if reason == "" {
			reason = ReasonNoUser
		}
		return webLoginRefused + reason
	}
	src, reason := login.ReadSource(p.WebLogin, p.LoginOwner(), p.OwnWebLogin(), p.OwnLoginOwner())
	if src == login.SourceRefused {
		return webLoginRefused + reason
	}
	return string(src)
}

// LoginNotice decides when the notice web_default_login is due: at the first look in state
// default, then once every hour while it stays so; leaving the default and coming back makes it
// due at once. Times are on the monotonic clock (since the daemon's start).
type LoginNotice struct {
	last time.Duration
	set  bool
}

// Due reports whether the notice is to be written now for state.
func (n *LoginNotice) Due(now time.Duration, state string) bool {
	if state != WebLoginDefault {
		n.set = false
		return false
	}
	if n.set && now-n.last < noticeEvery {
		return false
	}
	n.last, n.set = now, true
	return true
}

// WithWebLogin adds web_login to the output of nmbd --status: a line "web_login: <state>" after
// the plain answer, or the member "web_login" in the JSON object. It is the client's own
// reading of the two files (the daemon's record gets the field with P-10's wiring). An output
// that is not one JSON object is left as it is.
func WithWebLogin(answer []byte, state string, asJSON bool) []byte {
	if len(answer) == 0 {
		return answer
	}
	if !asJSON {
		return append(bytes.Clone(answer), []byte("web_login: "+state+"\n")...)
	}
	body := bytes.TrimRight(answer, "\n")
	if len(body) < 2 || body[0] != '{' || body[len(body)-1] != '}' {
		return answer
	}
	sep := ","
	if bytes.Equal(body, []byte("{}")) {
		sep = ""
	}
	quoted, err := json.Marshal(state)
	if err != nil {
		return answer
	}
	out := append(bytes.Clone(body[:len(body)-1]), []byte(sep+`"web_login":`)...)
	out = append(append(out, quoted...), '}')
	return append(out, answer[len(body):]...)
}

// webLoginOut is the status client's output with web_login added (StatusDeps). The client
// writes its whole answer in one Write; each Write gets the field, read from the files then.
type webLoginOut struct {
	to    io.Writer
	state func() string
	json  bool
}

func (w *webLoginOut) Write(p []byte) (int, error) {
	if _, err := w.to.Write(WithWebLogin(p, w.state(), w.json)); err != nil {
		return 0, err
	}
	return len(p), nil
}
