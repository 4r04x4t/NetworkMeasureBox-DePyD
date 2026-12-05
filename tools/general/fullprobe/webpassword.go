//go:build !router

package main

import (
	"fmt"
	"io"
	"os"

	"nmb/internal/fulld"
	"nmb/internal/web/login"
)

// exitRefused: the login client refused (its code is on stderr).
const exitRefused = 1

// webPassword is the client of nmbd --web-password and --web-password-clear on the root's
// places (package P-10a-1): the same internal/web/login calls on DIR/etc/web-login, so that
// the trace of the allow lists holds what that client does, and the traced daemon has a login
// file to serve its page with. It prints "web-login: set" or "cleared", or the refusal code;
// never a byte of the password. As nmbd's setWebPassword, a password is set only when the
// daemon's user is known (always below a root; on fulld.System only when root found it).
func webPassword(p fulld.Places, clear bool, in *os.File, stdout, stderr io.Writer) int {
	d := fulld.WebPassword(p, in)
	reason, done := p.Reason, "set"
	switch {
	case clear:
		reason, done = login.Clear(d), "cleared"
	case p.Known:
		reason = login.Set(d)
	case reason == "":
		reason = fulld.ReasonNoUser
	}
	if reason != "" {
		_, _ = fmt.Fprintf(stderr, "web-login: refused: %s\n", reason)
		return exitRefused
	}
	_, _ = io.WriteString(stdout, "web-login: "+done+"\n")
	return 0
}
