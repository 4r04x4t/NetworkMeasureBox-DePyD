//go:build !router

package backup_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"nmb/internal/web/api/backup"
	"nmb/internal/web/server"
)

// memFiles is the state folder's stored backups in memory; fail refuses every write.
type memFiles struct {
	m    map[string][]byte
	fail bool
}

func (m *memFiles) Read(name string) ([]byte, error) {
	b, ok := m.m[name]
	if !ok {
		return nil, backup.ErrMissing
	}
	return b, nil
}

func (m *memFiles) Write(name string, data []byte) error {
	if m.fail {
		return errors.New("disk full")
	}
	m.m[name] = append([]byte(nil), data...)
	return nil
}

func (m *memFiles) Remove(name string) error { delete(m.m, name); return nil }

type storedList struct {
	Slot   int                  `json:"slot"`
	Max    int                  `json:"max"`
	Stored []backup.StoredEntry `json:"stored"`
}

func listOf(t *testing.T, raw []byte) storedList {
	t.Helper()
	var l storedList
	if err := json.Unmarshal(raw, &l); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	return l
}

// Stored backups: owner only, at most MaxStored, the oldest replaced, never with root's secrets,
// named by slot only; get answers the archive, delete removes it.
func TestStored(t *testing.T) {
	b := newBed(t)
	if w := b.send("GET", "/api/backup/stored", ""); w.Code == 200 {
		t.Fatal("a list without a session")
	}
	if w := b.do("/api/backup/stored/save", `{}`); w.Code == 200 || len(b.files.m) != 0 {
		t.Fatal("a save without a session")
	}
	b.signIn()
	checkSaveRotates(t, b)
	checkGetDelete(t, b)
}

// checkSaveRotates: saves fill the slots, then overwrite the oldest; no stored file holds a
// secret.
func checkSaveRotates(t *testing.T, b *bed) {
	t.Helper()
	for i := 1; i <= backup.MaxStored+1; i++ {
		w := b.do("/api/backup/stored/save", `{}`)
		want := i
		if i > backup.MaxStored {
			want = 1 // the oldest
		}
		if l := listOf(t, w.Body.Bytes()); w.Code != 200 || l.Slot != want || len(l.Stored) != min(i, backup.MaxStored) {
			t.Fatalf("save %d: %d %s", i, w.Code, w.Body)
		}
	}
	for name, data := range b.files.m {
		if strings.Contains(string(data), "secretvalue") || !strings.HasPrefix(name, "backup-") {
			t.Fatalf("%s holds a secret or a wrong name", name)
		}
	}
}

// checkGetDelete: a stored backup is read back without secrets, bad slots are refused, a deleted
// slot is gone from the list.
func checkGetDelete(t *testing.T, b *bed) {
	t.Helper()
	w := b.do("/api/backup/stored/get", `{"slot":2}`)
	if _, err := backup.Parse(w.Body.Bytes()); w.Code != 200 || err != nil || strings.Contains(w.Body.String(), "secretvalue") {
		t.Fatalf("get: %d %v %s", w.Code, err, w.Body)
	}
	for _, bad := range []string{`{"slot":0}`, `{"slot":6}`, `{"slot":"../x"}`, `{}`, `{"slot":1,"name":"x"}`} {
		if w := b.do("/api/backup/stored/get", bad); w.Code != 400 {
			t.Errorf("%s: %d", bad, w.Code)
		}
	}
	w = b.do("/api/backup/stored/delete", `{"slot":2}`)
	if l := listOf(t, w.Body.Bytes()); w.Code != 200 || len(l.Stored) != backup.MaxStored-1 {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	if w := b.do("/api/backup/stored/get", `{"slot":2}`); errCode(w) != server.CodeNotFound {
		t.Fatalf("deleted slot: %d %s", w.Code, w.Body)
	}
	if w := b.send("GET", "/api/backup/stored", ""); w.Code != 200 || len(listOf(t, w.Body.Bytes()).Stored) != backup.MaxStored-1 {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
}

// The factory reset needs a session, the typed word and the password; it stores a backup first,
// removes the override file, marks the history and removes the other stored backups only when
// asked, and hands only the ticked parts to the root helper, which restarts nmbd.
func TestReset(t *testing.T) {
	b := newBed(t)
	if w := b.do("/api/backup/reset", `{"current_password":"`+password+`","confirm":"RESET"}`); w.Code == 200 || len(b.root) != 0 {
		t.Fatal("a reset without a session")
	}
	b.signIn()
	b.do("/api/backup/stored/save", `{}`)
	for _, bad := range []string{`{"current_password":"` + password + `","confirm":"reset"}`, `{"current_password":"` + password + `"}`,
		`{"current_password":"` + password + `","confirm":"RESET","shell":true}`, `{"current_password":"` + password + `","confirm":"RESET","login":"yes"}`} {
		if w := b.do("/api/backup/reset", bad); w.Code != 400 || len(b.written) != 0 || len(b.root) != 0 {
			t.Fatalf("%s: %d %s", bad, w.Code, w.Body)
		}
	}
	if w := b.do("/api/backup/reset", `{"current_password":"wrong","confirm":"RESET","history":true,"login":true}`); errCode(w) != server.CodeBadCredentials || b.erased != 0 || len(b.root) != 0 || len(b.files.m) != 1 {
		t.Fatalf("wrong password: %d %s", w.Code, w.Body)
	}
	checkResetRuns(t, b)
	if len(b.root) != 2 || strings.Join(b.root[1], ",") != "login,vpn" {
		t.Fatalf("root parts %v", b.root)
	}
	if last := b.audits[len(b.audits)-1]; last != "web_factory_reset:backup.reset,backup:3,overrides:done,history:at_restart,stored:done,login:requested,restart:requested" {
		t.Fatalf("%v", b.audits)
	}
}

// checkResetRuns: a plain reset keeps the history, the stored backups and the login; a full one
// clears what was ticked and hands the parts to the root helper.
func checkResetRuns(t *testing.T, b *bed) {
	t.Helper()
	w := b.do("/api/backup/reset", `{"current_password":"`+password+`","confirm":"RESET"}`)
	want := `{"backup":2,"overrides":"done","history":"skipped","stored":"skipped","login":"skipped","cleared":[],"restart":"requested"}`
	if w.Code != 200 || w.Body.String() != want || len(b.written) != 1 || b.written[0] != "" || len(b.files.m) != 2 || b.ownLogin != 0 {
		t.Fatalf("plain: %d %s %q", w.Code, w.Body, b.written)
	}
	w = b.do("/api/backup/reset", `{"current_password":"`+password+`","confirm":"RESET","history":true,"stored":true,"login":true,"vpn":true}`)
	want = `{"backup":3,"overrides":"done","history":"at_restart","stored":"done","login":"requested","cleared":["login","vpn"],"restart":"requested"}`
	if w.Code != 200 || w.Body.String() != want || b.erased != 1 || len(b.files.m) != 1 || b.files.m[backup.SlotName(3)] == nil || b.ownLogin != 1 {
		t.Fatalf("full: %d %s", w.Code, w.Body)
	}
}

// RESET: no backup, no reset: a backup that cannot be stored leaves everything as it was.
func TestResetNeedsBackup(t *testing.T) {
	b := newBed(t)
	b.signIn()
	b.files.fail = true
	w := b.do("/api/backup/reset", `{"current_password":"`+password+`","confirm":"RESET","history":true,"login":true,"bot":true}`)
	if errCode(w) != server.CodeUnavailable || len(b.written) != 0 || b.erased != 0 || b.ownLogin != 0 || len(b.root) != 0 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
