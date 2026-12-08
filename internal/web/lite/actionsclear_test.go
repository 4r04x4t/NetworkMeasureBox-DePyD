package lite

import (
	"bufio"
	"bytes"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

// Package RT-WEB-2, fix round 2, finding 7: the bytes of a settings form do not outlive the
// request: the request's body and the form's decoded values (the password among them) are
// cleared when the handler returns, whatever became of the request.

// keepAuth is an Auth that keeps the password's slice it was handed, as a faulty or curious
// check would, and notes what stood in it at the check.
type keepAuth struct {
	*fakeAuth
	kept [][]byte
	seen []string
}

func (k *keepAuth) Confirm(_ netip.Addr, _ string, pw []byte) LoginAnswer {
	k.kept, k.seen = append(k.kept, pw), append(k.seen, string(pw))
	return LoginAnswer{Result: LoginOK}
}

// formPeer is a connection that only has a peer address.
type formPeer struct{ net.Conn }

func (formPeer) RemoteAddr() net.Addr {
	return net.TCPAddrFromAddrPort(netip.AddrPortFrom(netip.AddrFrom4([4]byte{192, 0, 2, 9}), 40000))
}

func allZero(b []byte) bool { return !slices.ContainsFunc(b, func(c byte) bool { return c != 0 }) }

func TestSettingsFormClearsBodyAndForm(t *testing.T) {
	keep := &keepAuth{fakeAuth: newFakeAuth()}
	act := &fakeActions{confirm: true, answer: ActionAnswer{Body: 1}}
	b := newBed(t, func(c *Config) { c.Auth, c.Actions = keep, act })
	for _, c := range []struct {
		name, body string
		save, form bool
		checks     int
		status     string
	}{
		{"a save", "password=secret-password-1&port=5202", true, true, 1, "200"},
		{"a reset", "password=secret-password-2", false, true, 1, "200"},
		{"a save with an escaped password", "password=secret%2Dpassword%2D3&duration=9", true, true, 1, "200"},
		{"a field outside the list", "password=secret-password-4&bogus=1", true, true, 0, "400"},
		{"the password twice", "password=secret-password-5&password=secret-password-6", false, true, 0, "400"},
		{"a field on a reset", "password=secret-password-7&port=1", false, true, 0, "400"},
		{"not the form's type", "password=secret-password-8&port=5202", true, false, 0, "400"},
	} {
		body := []byte(c.body)
		var out bytes.Buffer
		w := bufio.NewWriter(&out)
		before := len(keep.kept)
		serve := b.srv.settingsReset
		if c.save {
			serve = b.srv.settingsSave
		}
		serve(exchange{c: formPeer{}, w: w, req: request{post: true, form: c.form, body: body, token: goodToken}})
		_ = w.Flush()
		if !strings.HasPrefix(out.String(), "HTTP/1.1 "+c.status) {
			t.Errorf("%s: answered %q, want %s", c.name, strings.SplitN(out.String(), "\r\n", 2)[0], c.status)
		}
		if !allZero(body) {
			t.Errorf("%s: the request's body still holds the form: %q", c.name, body)
		}
		if got := len(keep.kept) - before; got != c.checks {
			t.Fatalf("%s: %d password checks, want %d", c.name, got, c.checks)
		}
		for _, pw := range keep.kept[before:] {
			if !allZero(pw) || len(pw) == 0 {
				t.Errorf("%s: the form's password is not cleared after the request: %q", c.name, pw)
			}
		}
		if strings.Contains(out.String(), "secret") {
			t.Errorf("%s: the answer holds the password: %s", c.name, out.String())
		}
	}
	if want := []string{"secret-password-1", "secret-password-2", "secret-password-3"}; !slices.Equal(keep.seen, want) {
		t.Errorf("the password check got %q, want %q (it is cleared after the check, not before)", keep.seen, want)
	}
}
