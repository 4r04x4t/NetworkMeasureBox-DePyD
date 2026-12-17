//go:build !router

package fulld

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"nmb/internal/botstat"
	"nmb/internal/clock"
	"nmb/internal/ipc"
	"nmb/internal/maint"
	"nmb/internal/store"
	"nmb/internal/web/api/backup"
)

type fakeBackups struct{ saved int }

func (f *fakeBackups) StoredList() ([]backup.StoredEntry, error) {
	return []backup.StoredEntry{{Slot: 1, Made: 100, Bytes: 42}}, nil
}

func (f *fakeBackups) SaveStored(context.Context, string) (int, error) { f.saved++; return 2, nil }

func (f *fakeBackups) ExportJSON(context.Context) ([]byte, error) {
	return []byte(`{"format":"nmb-backup/1"}`), nil
}

type actionBed struct {
	a       botActions
	wants   [][]byte
	audits  []string
	purged  []int
	backups *fakeBackups
}

func newActionBed() *actionBed {
	b := &actionBed{backups: &fakeBackups{}}
	b.a = botActions{
		clk: clock.New(nil, nil),
		status: func() (maint.Status, error) {
			mem, cpu := uint64(5<<20), uint64(7e9)
			return maint.Status{Checked: 50, Services: []maint.Service{
				{Unit: "nmb-bot.service", Loaded: true, Active: "active", MemBytes: &mem, CPUNs: &cpu},
				{Unit: "sshd.service", Loaded: true, Active: "active"}, // not NMB's: never shown
				{Unit: "nmb-wg.service", Active: "Bad State"},
			}}, nil
		},
		want:    func(p []byte) error { b.wants = append(b.wants, p); return nil },
		random:  func(p []byte) error { copy(p, "abcdefgh"); return nil },
		backups: b.backups,
		purge: func(_ context.Context, days int) (int64, error) {
			b.purged = append(b.purged, days)
			if days == 99 {
				return 0, store.Refused(codeUnsynced, nil)
			}
			return 12, nil
		},
		audit: func(event string, _ ...string) { b.audits = append(b.audits, event) },
	}
	return b
}

func (b *actionBed) call(t *testing.T, verb string, args any) botstat.Done {
	t.Helper()
	raw, _ := json.Marshal(args)
	for _, v := range b.a.verbs() {
		if v.Name != verb {
			continue
		}
		out, err := v.Handle(t.Context(), &ipc.Request{Verb: verb, Args: raw})
		if err != nil {
			t.Fatalf("%s: %v", verb, err)
		}
		d, ok := out.(botstat.Done)
		if !ok || !d.Check() {
			t.Fatalf("%s: answer %#v", verb, out)
		}
		return d
	}
	t.Fatalf("no verb %s", verb)
	return botstat.Done{}
}

// BOTP slice 3: services.status shows only the fixed list's units, with systemd's figures.
func TestBotServicesOnlyNMB(t *testing.T) {
	s := newActionBed().a.services()
	if !s.Known || !s.Check() || len(s.Units) != 2 {
		t.Fatalf("services %#v", s)
	}
	if u := s.Units[0]; u.MemBytes == nil || *u.MemBytes != 5<<20 || u.CPUNs == nil {
		t.Fatalf("figures lost: %#v", u)
	}
	if s.Units[1].Active != "unknown" || s.Units[1].MemBytes != nil {
		t.Fatalf("an odd state or a missing figure must not pass raw: %#v", s.Units[1])
	}
	b := newActionBed()
	b.a.status = func() (maint.Status, error) { return maint.Status{}, errors.New("no file") }
	if s := b.a.services(); s.Known || !s.Check() {
		t.Fatal("an unread audit must say not known")
	}
}

// BOTP slice 3: only allow-listed units are written to the helper's request; each restart is
// audited; nothing else is written.
func TestBotRestartAllowList(t *testing.T) {
	b := newActionBed()
	for _, u := range []string{"sshd.service", "nmbd.service", "1234", "", "nmb-bot.service; reboot"} {
		if d := b.call(t, botstat.VerbRestart, botstat.RestartArgs{Unit: u}); d.Done || d.Code != codeNotAllowed {
			t.Fatalf("%q: %#v", u, d)
		}
	}
	if len(b.wants) != 0 || len(b.audits) != 0 {
		t.Fatal("a refused unit wrote a request")
	}
	if d := b.call(t, botstat.VerbRestart, botstat.RestartArgs{Unit: "nmb-wg.service"}); !d.Done {
		t.Fatalf("%#v", d)
	}
	w, err := maint.ParseWant(b.wants[0])
	if err != nil || w.Action != maint.ActRestart || w.Unit != "nmb-wg.service" || b.audits[0] != eventBotRestart {
		t.Fatalf("request %s, audits %v", b.wants[0], b.audits)
	}
}

// BOTP slice 3: a purge's days are bounded; a purge without a synchronised clock is refused;
// a done purge is audited.
func TestBotPurge(t *testing.T) {
	b := newActionBed()
	for _, d := range []int{0, -1, botstat.PurgeMaxDays + 1} {
		if got := b.call(t, botstat.VerbPurge, botstat.PurgeArgs{Days: d}); got.Code != codeBadDays {
			t.Fatalf("days %d: %#v", d, got)
		}
	}
	if len(b.purged) != 0 {
		t.Fatal("out-of-bounds days reached the store")
	}
	if got := b.call(t, botstat.VerbPurge, botstat.PurgeArgs{Days: 99}); got.Code != codeUnsynced {
		t.Fatalf("%#v", got)
	}
	if got := b.call(t, botstat.VerbPurge, botstat.PurgeArgs{Days: 30}); !got.Done || got.Rows != 12 {
		t.Fatalf("%#v", got)
	}
	if len(b.audits) != 1 || b.audits[0] != eventBotPurge {
		t.Fatalf("audits %v", b.audits)
	}
}

// BOTP slice 3: the backup list and a save through the backup area's path, audited.
func TestBotBackups(t *testing.T) {
	b := newActionBed()
	l, err := b.a.backupList()
	if err != nil || !l.Check() || len(l.Stored) != 1 || l.Max != backup.MaxStored {
		t.Fatalf("%#v %v", l, err)
	}
	if d := b.call(t, botstat.VerbBackupSave, nil); !d.Done || d.Slot != 2 || b.backups.saved != 1 || b.audits[0] != eventBotBackup {
		t.Fatalf("%#v", d)
	}
}
