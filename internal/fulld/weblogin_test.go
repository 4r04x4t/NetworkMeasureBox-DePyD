//go:build !router

package fulld

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/web/login"
)

// Package S-01h D5(c): the status field web_login and the hourly notice.

func tempPlaces(t *testing.T) Places {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, folderName), 0o700); err != nil {
		t.Fatal(err)
	}
	uid, gid := uint32(os.Getuid()), uint32(os.Getgid()) // #nosec G115 -- never negative on Linux
	return Places{StateRoot: dir, WebLogin: filepath.Join(dir, "etc-web-login"), RootUID: uid, UID: uid, GID: gid, Known: true}
}

func hashLine(t *testing.T) []byte {
	t.Helper()
	h, err := login.NewHash([]byte("a long test password"), 10000, func(p []byte) error { clear(p); return nil })
	if err != nil {
		t.Fatal(err)
	}
	return h.Format()
}

// TestStatusWebLoginField: default, own, root and refused:<reason>.
func TestStatusWebLoginField(t *testing.T) {
	p := tempPlaces(t)
	if got := p.WebLoginState(); got != WebLoginDefault {
		t.Fatalf("no files: %q", got)
	}
	if err := login.WriteOwn(p.OwnWebLogin(), hashLine(t)); err != nil {
		t.Fatal(err)
	}
	if got := p.WebLoginState(); got != WebLoginOwn {
		t.Fatalf("own file: %q", got)
	}
	if err := login.WriteFile(p.WebLogin, hashLine(t), p.LoginOwner()); err != nil {
		t.Fatal(err)
	}
	if got := p.WebLoginState(); got != WebLoginRoot {
		t.Fatalf("root's file: %q", got)
	}
	if err := os.WriteFile(p.WebLogin, []byte("no hash\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := p.WebLoginState(); got != "refused:"+login.ReasonFormat {
		t.Fatalf("bad root file: %q", got)
	}
	p.Known, p.Reason = false, ReasonStateOwner
	if got := p.WebLoginState(); got != "refused:"+ReasonStateOwner {
		t.Fatalf("unknown user: %q", got)
	}
	if madeUp().OwnWebLogin() != strings.Join([]string{"", "var", "lib", "nmbd", "web-login"}, "/") {
		t.Fatalf("own path %q", madeUp().OwnWebLogin())
	}
}

// TestDefaultNoticeHourly: at once, then once an hour while default; again at once after a
// change away and back.
func TestDefaultNoticeHourly(t *testing.T) {
	var n LoginNotice
	steps := []struct {
		at    time.Duration
		state string
		due   bool
	}{{0, WebLoginDefault, true}, {time.Minute, WebLoginDefault, false}, {59 * time.Minute, WebLoginDefault, false},
		{60 * time.Minute, WebLoginDefault, true}, {90 * time.Minute, WebLoginDefault, false}, {2 * time.Hour, WebLoginDefault, true},
		{2*time.Hour + time.Second, WebLoginOwn, false}, {3 * time.Hour, WebLoginOwn, false},
		{3*time.Hour + time.Second, WebLoginDefault, true}, {3*time.Hour + 2*time.Second, "refused:format", false}}
	for _, s := range steps {
		if got := n.Due(s.at, s.state); got != s.due {
			t.Fatalf("at %v in %s: due %v, want %v", s.at, s.state, got, s.due)
		}
	}
	if NoticeDefaultLogin != "web_default_login" || strings.Contains(NoticeDefaultMsg, "%") {
		t.Fatal("notice name")
	}
}

// TestWithWebLogin: the plain line and the JSON member.
func TestWithWebLogin(t *testing.T) {
	if got := string(WithWebLogin([]byte("daemon: ok\n"), "default", false)); got != "daemon: ok\nweb_login: default\n" {
		t.Fatalf("plain %q", got)
	}
	got := WithWebLogin([]byte(`{"known":true,"record":{"state":"ok"}}`+"\n"), "refused:owner", true)
	var m map[string]any
	if err := json.Unmarshal(got, &m); err != nil || m["web_login"] != "refused:owner" || m["known"] != true || got[len(got)-1] != '\n' {
		t.Fatalf("json %q %v", got, err)
	}
	if got := WithWebLogin([]byte("not json"), "default", true); string(got) != "not json" {
		t.Fatalf("non-object %q", got)
	}
	if got := WithWebLogin(nil, "default", false); len(got) != 0 {
		t.Fatal("an empty answer got a line")
	}
}

// TestStatusDepsAddWebLogin: nmbd --status of the full build prints web_login.
func TestStatusDepsAddWebLogin(t *testing.T) {
	p := tempPlaces(t)
	var out strings.Builder
	d := StatusDeps(p, false, &out, nil)
	if n, err := d.Out.Write([]byte("daemon: ok\n")); err != nil || n != len("daemon: ok\n") {
		t.Fatal(n, err)
	}
	if out.String() != "daemon: ok\nweb_login: default\n" {
		t.Fatalf("%q", out.String())
	}
}
