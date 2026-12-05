//go:build !router

package remote

import (
	"errors"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

type fakeSys struct {
	accts    []Account
	keys     map[string]string
	eff      map[string]Effective // per user; "" = every user
	dropin   bool
	testFail bool
	stuck    bool // an earlier file wins: -T keeps passwords on
	found    bool
	running  bool
	calls    []string
}

func (f *fakeSys) Accounts() ([]Account, error) { return f.accts, nil }
func (f *fakeSys) Effective(u string) (Effective, error) {
	e := Effective{"passwordauthentication": "yes", "kbdinteractiveauthentication": "yes", "permitrootlogin": "yes"}
	for k, v := range f.eff[""] {
		e[k] = v
	}
	for k, v := range f.eff[u] {
		e[k] = v
	}
	if f.dropin && !f.stuck {
		e["passwordauthentication"], e["kbdinteractiveauthentication"], e["permitrootlogin"] = "no", "no", "without-password"
	}
	return e, nil
}
func (f *fakeSys) Test() error {
	if f.testFail {
		return errors.New("bad")
	}
	return nil
}
func (f *fakeSys) DropinPresent() bool { return f.dropin }
func (f *fakeSys) WriteDropin() error {
	f.dropin = true
	f.calls = append(f.calls, "write")
	return nil
}
func (f *fakeSys) RemoveDropin() error {
	f.dropin = false
	f.calls = append(f.calls, "remove")
	return nil
}
func (f *fakeSys) ReadKeys(p string) ([]byte, error) {
	if k, ok := f.keys[p]; ok {
		return []byte(k), nil
	}
	return nil, errors.New("none")
}
func (f *fakeSys) UnitFound() bool { return f.found }
func (f *fakeSys) Running() bool   { return f.running }
func (f *fakeSys) Enable() error   { f.running = true; f.calls = append(f.calls, "enable"); return nil }
func (f *fakeSys) Disable() error {
	f.running = false
	f.calls = append(f.calls, "disable")
	return nil
}
func (f *fakeSys) Reload() error { f.calls = append(f.calls, "reload"); return nil }

type memStore struct {
	p  *Pending
	st Status
}

func (m *memStore) LoadPending() (Pending, bool) {
	if m.p == nil {
		return Pending{}, false
	}
	return *m.p, true
}
func (m *memStore) SavePending(p Pending) error { m.p = &p; return nil }
func (m *memStore) ClearPending() error         { m.p = nil; return nil }
func (m *memStore) LoadStatus() Status          { return m.st }
func (m *memStore) SaveStatus(s Status) error   { m.st = s; return nil }

const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExample owner@laptop\n"

func bed() (*Applier, *fakeSys, *memStore, *int64) {
	now := int64(1000)
	f := &fakeSys{found: true, running: true, accts: []Account{{"root", "/root"}, {"user", "/home/user"}},
		keys: map[string]string{}, eff: map[string]Effective{}}
	m := &memStore{}
	return &Applier{Sys: f, Store: m, Now: func() int64 { return now }}, f, m, &now
}

func want(s string) []byte { return []byte(s) }

func TestWantReader(t *testing.T) {
	for _, bad := range []string{``, `{}`, `{"id":"0123456789abcdeF","enabled":true}`, `{"id":"0123456789abcdef","x":1}`,
		`{"id":"0123456789abcdef","confirm_s":5}`, `{"id":"0123456789abcdef"} {}`, `{"id":"0123456789abcdef","enabled":"yes"}`,
		`{"id":"0123456789abcdef","enabled":true,"keys_only":true,"confirm_s":300,"pad":"` + strings.Repeat("a", 200) + `"}`} {
		if _, err := ParseWant([]byte(bad)); err == nil {
			t.Errorf("taken: %s", bad)
		}
	}
	w, err := ParseWant(want(`{"enabled":true,"keys_only":false,"id":"0123456789abcdef"}`))
	if err != nil || w.ConfirmS != ConfirmDefault {
		t.Fatalf("%+v %v", w, err)
	}
}

func FuzzWant(f *testing.F) {
	f.Add([]byte(`{"enabled":true,"keys_only":true,"id":"0123456789abcdef","confirm_s":300}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		w, err := ParseWant(b)
		if err == nil && (!IDOK(w.ID) || w.ConfirmS < ConfirmMin || w.ConfirmS > ConfirmMax || len(b) > WantMax) {
			t.Fatalf("%+v", w)
		}
	})
}

// No key, a key only for an account sshd denies, or a key in a file sshd does not read: refused.
func TestRefuseWithoutKey(t *testing.T) {
	a, f, _, _ := bed()
	ko := want(`{"enabled":true,"keys_only":true,"id":"0000000000000001"}`)
	if st := a.Run(ko); st.LastResult != ResRefused || st.Reason != ReasonNoKey || f.dropin {
		t.Fatalf("%+v", st)
	}
	f.keys["/home/user/.ssh/other_keys"] = key // a file sshd does not read
	f.eff["user"] = Effective{"denyusers": "user"}
	f.keys["/home/user/.ssh/authorized_keys"] = key
	if st := a.Run(want(`{"enabled":true,"keys_only":true,"id":"0000000000000002"}`)); st.Reason != ReasonNoKey {
		t.Fatalf("denied user counted: %+v", st)
	}
	f.eff["user"] = Effective{"authorizedkeysfile": "/srv/keys/%u"}
	if st := a.Run(want(`{"enabled":true,"keys_only":true,"id":"0000000000000003"}`)); st.Reason != ReasonNoKey {
		t.Fatalf("a file sshd does not read counted: %+v", st)
	}
	f.keys["/srv/keys/user"] = `command="x" ` + key
	if st := a.Run(want(`{"enabled":true,"keys_only":true,"id":"0000000000000004"}`)); st.LastResult != ResApplied || !st.KeysOnly || st.Accounts != 1 {
		t.Fatalf("%+v", st)
	}
}

func TestSshdRejectsDropin(t *testing.T) {
	a, f, _, _ := bed()
	f.keys["/root/.ssh/authorized_keys"] = key
	f.testFail = true
	if st := a.Run(want(`{"enabled":true,"keys_only":true,"id":"0000000000000001"}`)); st.LastResult != ResRejected || f.dropin || !f.running {
		t.Fatalf("%+v %v", st, f.calls)
	}
}

// sshd -T still says passwords (an earlier drop-in wins): refused and restored.
func TestEffectiveCheck(t *testing.T) {
	a, f, m, _ := bed()
	f.keys["/root/.ssh/authorized_keys"] = key
	f.stuck = true
	if st := a.Run(want(`{"enabled":true,"keys_only":true,"id":"0000000000000001"}`)); st.LastResult != ResRejected || f.dropin || m.p != nil {
		t.Fatalf("%+v", st)
	}
}

func TestRevertWithoutConfirm(t *testing.T) {
	a, f, m, now := bed()
	st := a.Run(want(`{"enabled":false,"keys_only":false,"id":"0000000000000001","confirm_s":300}`))
	if st.LastResult != ResApplied || f.running || st.PendingUntil != 1300 {
		t.Fatalf("%+v", st)
	}
	*now = 1299
	if a.Run(nil); f.running {
		t.Fatal("reverted early")
	}
	*now = 1300
	if st = a.Run(nil); st.LastResult != ResReverted || !f.running || m.p != nil {
		t.Fatalf("%+v", st)
	}
}

func TestConfirmKeeps(t *testing.T) {
	a, f, m, now := bed()
	f.keys["/root/.ssh/authorized_keys"] = key
	a.Run(want(`{"enabled":true,"keys_only":true,"id":"0000000000000001"}`))
	if st := a.Run(want(`{"enabled":true,"keys_only":true,"id":"0000000000000009","confirm":true}`)); st.Reason != ReasonNoPending {
		t.Fatalf("wrong id confirmed: %+v", st)
	}
	if st := a.Run(want(`{"enabled":true,"keys_only":true,"id":"0000000000000001","confirm":true}`)); st.LastResult != ResConfirmed || m.p != nil {
		t.Fatalf("%+v", st)
	}
	*now = 5000
	if st := a.Run(nil); !st.KeysOnly || !f.dropin {
		t.Fatalf("reverted after confirm: %+v", st)
	}
	// turning keys-only off adds a way in: no window
	if st := a.Run(want(`{"enabled":true,"keys_only":false,"id":"0000000000000002"}`)); st.PendingID != "" || f.dropin {
		t.Fatalf("%+v", st)
	}
}

// A second change inside the window keeps the first state as the way back.
func TestChainedChangeKeepsWayBack(t *testing.T) {
	a, f, _, now := bed()
	f.keys["/root/.ssh/authorized_keys"] = key
	a.Run(want(`{"enabled":true,"keys_only":true,"id":"0000000000000001"}`))
	a.Run(want(`{"enabled":false,"keys_only":true,"id":"0000000000000002"}`))
	*now = 2000
	if st := a.Run(nil); st.LastResult != ResReverted || !f.running || f.dropin {
		t.Fatalf("%+v %v", st, f.calls)
	}
}

func TestNoUnit(t *testing.T) {
	a, f, _, _ := bed()
	f.found = false
	if st := a.Run(want(`{"enabled":false,"keys_only":false,"id":"0000000000000001"}`)); st.Reason != ReasonNoUnit || st.Unit != "missing" {
		t.Fatalf("%+v", st)
	}
}

// The same file read again (the timer) is not handled twice.
func TestSameRequestOnce(t *testing.T) {
	a, f, _, _ := bed()
	f.keys["/root/.ssh/authorized_keys"] = key
	a.Run(want(`{"enabled":true,"keys_only":true,"id":"0000000000000001"}`))
	c := want(`{"enabled":true,"keys_only":true,"id":"0000000000000001","confirm":true}`)
	a.Run(c)
	if st := a.Run(c); st.LastResult != ResConfirmed {
		t.Fatalf("%+v", st)
	}
}

func TestParsers(t *testing.T) {
	acc := ParsePasswd([]byte("root:x:0:0:root:/root:/bin/bash\ndaemon:x:1:1::/usr/sbin:/usr/sbin/nologin\n" +
		"user:x:1000:1000::/home/user:/bin/bash\nsvc:x:1001:1001::/var/svc:/bin/false\nbad:x:1002:1002::rel:/bin/sh\nshort:x:1\n"))
	if len(acc) != 2 || acc[0].Name != "root" || acc[1].Home != "/home/user" {
		t.Fatalf("%+v", acc)
	}
	e := ParseEffective([]byte("port 22\nPasswordAuthentication no\npermitrootlogin without-password\nallowusers a\nallowusers b\n"))
	if e["passwordauthentication"] != "no" || e["allowusers"] != "a b" || e["port"] != "" {
		t.Fatalf("%v", e)
	}
	if !takesDropin(Effective{"passwordauthentication": "no", "kbdinteractiveauthentication": "no", "permitrootlogin": "without-password"}) {
		t.Fatal("without-password is prohibit-password")
	}
	if got := keyFiles("%h/.k %%x /abs/%u none bad%z", Account{"u", "/home/u"}); strings.Join(got, ",") != "/home/u/.k,/home/u/%x,/abs/u" {
		t.Fatalf("%v", got)
	}
}
