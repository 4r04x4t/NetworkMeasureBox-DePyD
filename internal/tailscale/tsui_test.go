//go:build !router

package tailscale

import (
	"context"
	"encoding/json"
	nmbclock "nmb/internal/clock"
	"strings"
	"testing"
	"time"
)

// TS-UI: the DNS facts, the SSH and accept-DNS prefs, and the auth key login.
func TestTSUIStatusAndPrefs(t *testing.T) {
	f := newFake(t, statusRunning, `{"WantRunning": true, "RunSSH": true, "CorpDNS": true}`)
	c := New(f.path, nmbclock.New(nil, nil))
	st, err := c.Read(context.Background(), time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC), true)
	if err != nil || st.DNSSuffix == nil || *st.DNSSuffix != "tail1234.ts.net" || st.MagicDNS == nil || !*st.MagicDNS {
		t.Fatalf("%+v %v", st, err)
	}
	if st.Prefs == nil || !st.Prefs.RunSSH || !st.Prefs.AcceptDNS {
		t.Fatalf("prefs %+v", st.Prefs)
	}
	if b, _ := json.Marshal(st); strings.Contains(string(b), "owner@example.com") {
		t.Fatal("the tailnet's name is shown")
	}
	applyPrefs(t, c, f)
}

// applyPrefs: a change of SSH and DNS patches only those two preferences.
func applyPrefs(t *testing.T, c *Client, f *fakeAPI) {
	t.Helper()
	off, on := false, true
	if err := c.Apply(context.Background(), Change{RunSSH: &off, AcceptDNS: &on}, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	m := f.lastPatch()
	if m["RunSSHSet"] != true || m["RunSSH"] != nil || m["CorpDNSSet"] != true || m["CorpDNS"] != true || len(m) != 3 {
		t.Fatalf("patch %v", m)
	}
}

func TestLoginAuthKey(t *testing.T) {
	f := newFake(t, statusRunning, prefsPlain)
	c := New(f.path, nmbclock.New(nil, nil))
	for _, bad := range []string{"", "tskey-short", "nokey-auth-0123456789abcdef", "tskey-auth-0123456789\nabc", "tskey-auth-" + strings.Repeat("a", 200), "tskey-auth-k1;rm"} {
		if err := c.LoginAuthKey(context.Background(), bad); err != ErrBadAuthKey {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if len(f.posts) != 0 {
		t.Fatalf("sent %v", f.posts)
	}
	key := "tskey-auth-kAbCdE1CNTRL-0123456789abcdefABCDEF"
	if err := c.LoginAuthKey(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	if f.bodies["/localapi/v0/start"] != `{"AuthKey":"`+key+`"}` {
		t.Fatalf("start body %q", f.bodies["/localapi/v0/start"])
	}
	if m := f.lastPatch(); m["WantRunningSet"] != true || m["WantRunning"] != true {
		t.Fatalf("patch %v", m)
	}
}
