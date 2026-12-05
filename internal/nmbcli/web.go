//go:build !router

package nmbcli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"nmb/internal/clock"
	"strings"
	"time"
)

// The web reader: the owner's login on the box's own web API, one fixed GET address per
// command, the session ended after it. The password comes on standard input only (a pipe or a
// file, never a terminal, where it would be echoed; as nmbd --web-password), at most
// maxPassword bytes; it is never printed, logged or put in an address.

// Bounds of the web reader.
const (
	maxPassword = 128      // auth.login's password
	maxAnswer   = 16 << 20 // one answer (the report is the largest)
	webTimeout  = 60 * time.Second
	ownerName   = "admin" // the web's one user (internal/web/server.OwnerName)
	cookieName  = "nmb_sid"
	csrfHeader  = "X-NMB-CSRF"
)

// Web is the web API of this box.
type Web struct {
	Base   string // "http://127.0.0.1:8080": loopback only
	Client *http.Client
	Clock  clock.Clock // bounds each command and the logout
}

// webPath is each read's fixed address.
func webPath(name string) string {
	return map[string]string{
		"status": "/api/status", "speed results": "/api/speed/results", "outages": "/api/outages",
		"config list": "/api/config", "config get": "/api/config", "report": "/api/report/dossier",
	}[name]
}

// errLogin is a refused login (wrong password, lockout): one text whatever the reason.
var errLogin = errors.New("login refused")

// viaWeb runs a read through the web API.
func viaWeb(d Deps, c call) int {
	fail := func(reason string) int {
		_, _ = fmt.Fprintf(d.Stderr, "nmb-cli: %s: refused: %s\n", c.name, reason)
		return ExitFailure
	}
	if c.name == "config get" && !keyName(c.arg) {
		_, _ = fmt.Fprintf(d.Stderr, "nmb-cli: config get: bad key name\n")
		return ExitUsage
	}
	pw, err := readPassword(d)
	if err != nil {
		return fail(err.Error())
	}
	ctx, cancel := d.Web.Clock.WithTimeout(context.Background(), webTimeout)
	defer cancel()
	s, err := d.Web.login(ctx, pw)
	if err != nil {
		return fail(err.Error())
	}
	defer d.Web.logout(s)
	body, err := d.Web.get(ctx, s, webPath(c.name))
	if err != nil {
		return fail(err.Error())
	}
	return show(d, c, body)
}

// show prints an answer: JSON as it came (one member for config get), the report as it is.
func show(d Deps, c call, body []byte) int {
	if c.name == "config get" {
		var all map[string]json.RawMessage
		v, ok := json.RawMessage(nil), false
		if json.Unmarshal(body, &all) == nil {
			v, ok = all[c.arg]
		}
		if !ok {
			_, _ = fmt.Fprintf(d.Stderr, "nmb-cli: config get: refused: unknown_key\n")
			return ExitFailure
		}
		body, _ = json.Marshal(map[string]json.RawMessage{c.arg: v})
	}
	if c.name != "report" && !json.Valid(body) {
		_, _ = fmt.Fprintf(d.Stderr, "nmb-cli: %s: refused: bad_answer\n", c.name)
		return ExitFailure
	}
	_, _ = d.Stdout.Write(body)
	if c.name != "report" {
		_, _ = io.WriteString(d.Stdout, "\n")
	}
	return ExitOK
}

// readPassword takes the first line of standard input.
func readPassword(d Deps) (string, error) {
	if d.StdinTerminal || d.Stdin == nil {
		return "", errors.New("the password goes on standard input from a pipe or a file, never a terminal")
	}
	line, err := bufio.NewReader(io.LimitReader(d.Stdin, maxPassword+2)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", errors.New("standard input cannot be read")
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	if line == "" || len(line) > maxPassword {
		return "", errors.New("the password on standard input is empty or longer than 128 bytes")
	}
	return line, nil
}

// session is one login: its cookie and CSRF token.
type session struct{ cookie, csrf string }

func (w Web) login(ctx context.Context, pw string) (session, error) {
	in, _ := json.Marshal(map[string]string{"username": ownerName, "password": pw})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.Base+"/api/auth/login", bytes.NewReader(in))
	if err != nil {
		return session{}, errors.New("bad web address")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := w.Client.Do(req)
	if err != nil {
		return session{}, errors.New("the web API does not answer")
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		CSRF       string `json:"csrf"`
		MustChange bool   `json:"must_change_password"`
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &out) != nil {
		return session{}, errLogin
	}
	s := session{csrf: out.CSRF}
	for _, c := range resp.Cookies() {
		if c.Name == cookieName {
			s.cookie = c.Value
		}
	}
	switch {
	case s.cookie == "":
		return session{}, errLogin
	case out.MustChange:
		w.logout(s)
		return session{}, errors.New("the web password must be changed first (on the web page)")
	}
	return s, nil
}

func (w Web) get(ctx context.Context, s session, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.Base+path, nil)
	if err != nil {
		return nil, errors.New("bad web address")
	}
	req.AddCookie(sessionCookie(s.cookie))
	resp, err := w.Client.Do(req)
	if err != nil {
		return nil, errors.New("the web API does not answer")
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	switch {
	case err != nil || len(raw) > maxAnswer:
		return nil, errors.New("bad_answer")
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("the web API answered %d", resp.StatusCode)
	}
	return raw, nil
}

// logout ends the session (best effort, with its own short bound).
func (w Web) logout(s session) {
	ctx, cancel := w.Clock.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.Base+"/api/auth/logout", nil)
	if err != nil {
		return
	}
	req.AddCookie(sessionCookie(s.cookie))
	req.Header.Set(csrfHeader, s.csrf)
	if resp, err := w.Client.Do(req); err == nil {
		_ = resp.Body.Close()
	}
}

// keyName is a setting's API name: lower-case letters, digits, '_' and '.', 1..64.
func keyName(s string) bool {
	return s != "" && len(s) <= 64 && strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789_.") == ""
}

// sessionCookie is the session cookie the CLI sends back. A request carries only the name and the
// value; the attributes are set so that the value is never mistaken for a cookie to set.
func sessionCookie(v string) *http.Cookie {
	return &http.Cookie{Name: cookieName, Value: v, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode}
}
