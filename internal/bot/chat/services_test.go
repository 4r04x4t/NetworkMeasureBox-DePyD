//go:build !router

package chat

import (
	"context"
	"strings"
	"testing"
	"time"

	"nmb/internal/bot/bottest"
	"nmb/internal/bot/secret"
	"nmb/internal/botstat"
)

// svcNmbd is the fake nmbd with the service verbs (package BOTP slice 3).
type svcNmbd struct {
	*fakeNmbd
	restarts []string
	saves    int
	purges   []int
	code     string
}

func (s *svcNmbd) done() botstat.Done {
	if s.code != "" {
		return botstat.Done{Code: s.code}
	}
	return botstat.Done{Done: true, Rows: 9, Slot: 3}
}

func (s *svcNmbd) Services(context.Context) (botstat.Services, error) {
	mem, cpu := uint64(3<<20), uint64(4e9)
	return botstat.Services{Known: true, Checked: now().Unix(), Units: []botstat.Unit{
		{Unit: "nmb-bot.service", Loaded: true, Active: "active", MemBytes: &mem, CPUNs: &cpu},
		{Unit: "nmb-wg.service", Active: "inactive"}}}, nil
}

func (s *svcNmbd) Restart(_ context.Context, u string) (botstat.Done, error) {
	s.restarts = append(s.restarts, u)
	return s.done(), nil
}

func (s *svcNmbd) Backups(context.Context) (botstat.Backups, error) {
	return botstat.Backups{Max: 5, Stored: []botstat.Backup{{Slot: 1, Made: now().Unix(), Bytes: 2048}}}, nil
}

func (s *svcNmbd) SaveBackup(context.Context) (botstat.Done, error) { s.saves++; return s.done(), nil }

func (s *svcNmbd) Purge(_ context.Context, d int) (botstat.Done, error) {
	s.purges = append(s.purges, d)
	return s.done(), nil
}

func (s *svcNmbd) actions() int { return len(s.restarts) + s.saves + len(s.purges) }

func svcBed(t *testing.T, lang string) (*bed, *svcNmbd) {
	b := newBed(t, lang)
	s := &svcNmbd{fakeNmbd: b.n}
	b.b.cfg.Nmbd = s
	return b, s
}

// BOTP slice 3: /tasks, /top and /ps show the NMB services with memory and CPU; a figure not
// counted is "--".
func TestTasks(t *testing.T) {
	b, _ := svcBed(t, "en")
	for _, c := range []string{"/tasks", "/top", "/ps"} {
		b.clk.Advance(commandRefill)
		text := b.one(c)
		if !strings.Contains(text, "nmb-bot.service: active, 3.0 MiB, 4 s") || !strings.Contains(text, "nmb-wg.service: not installed, -- MiB, -- s") {
			t.Errorf("%s: %q", c, text)
		}
	}
}

// tapOf sends c, checks that nothing happened yet, and gives the confirmation button's data.
func tapOf(t *testing.T, b *bed, s *svcNmbd, c, prefix string) string {
	t.Helper()
	before := s.actions()
	b.clk.Advance(commandRefill)
	b.say(c)
	kb := b.rec.lastKeys()
	if len(kb) != 1 || !strings.HasPrefix(kb[0][0].Data, prefix) || s.actions() != before {
		t.Fatalf("%s: keys %v, actions %d", c, kb, s.actions())
	}
	return kb[0][0].Data
}

// BOTP slice 3: nothing happens without the tap; a tap is good once, in its own chat, for its
// own command; a stranger's command or tap does nothing.
func TestServiceActionsConfirm(t *testing.T) {
	b, s := svcBed(t, "en")
	tap := tapOf(t, b, s, "/kill nmb-wg", "/kill go ")
	b.press(tap, bottest.ChatB)
	b.press(strings.Replace(tap, "/kill", "/purge", 1), bottest.ChatA) // another command's tap
	b.rec.take()
	if s.actions() != 0 {
		t.Fatal("a stranger's or another command's tap was taken")
	}
	tap = tapOf(t, b, s, "/kill nmb-wg", "/kill go ")
	b.press(tap, bottest.ChatA)
	b.press(tap, bottest.ChatA) // once only
	if got := b.rec.take(); len(s.restarts) != 1 || s.restarts[0] != "nmb-wg.service" || !strings.Contains(got[0].Text, "requested") || !strings.Contains(got[1].Text, "expired") {
		t.Fatalf("%v %+v", s.restarts, got)
	}
	tap = tapOf(t, b, s, "/backup", "/backup go ")
	b.press(tap, bottest.ChatA)
	if got := b.rec.take(); s.saves != 1 || !strings.Contains(got[0].Text, "slot 3") {
		t.Fatalf("%d %+v", s.saves, got)
	}
	checkPurgeTapExpires(t, b, s)
	checkStrangerSeesNothing(t, b)
	if s.actions() != 3 {
		t.Fatalf("actions %d", s.actions())
	}
}

// checkPurgeTapExpires: an expired tap purges nothing; a fresh one purges once.
func checkPurgeTapExpires(t *testing.T, b *bed, s *svcNmbd) {
	t.Helper()
	tap := tapOf(t, b, s, "/purge 30", "/purge go ")
	b.clk.Advance(confirmFor + time.Second)
	b.press(tap, bottest.ChatA)
	if len(s.purges) != 0 {
		t.Fatal("an expired tap purged")
	}
	tap = tapOf(t, b, s, "/purge 30", "/purge go ")
	b.press(tap, bottest.ChatA)
	if got := b.rec.take(); len(s.purges) != 1 || s.purges[0] != 30 || !strings.Contains(got[len(got)-1].Text, "Deleted 9") {
		t.Fatalf("%v %+v", s.purges, got)
	}
}

// checkStrangerSeesNothing: a stranger's commands show no unit, size or button.
func checkStrangerSeesNothing(t *testing.T, b *bed) {
	t.Helper()
	for _, c := range []string{"/tasks", "/kill nmb-wg", "/backup", "/purge 30"} {
		b.b.Handle(context.Background(), msg(bottest.ChatB, c, time.Second), now(), true)
		for _, m := range b.rec.take() {
			if m.ChatID != bottest.ChatB || (strings.Contains(m.Text, "nmb-wg") || strings.Contains(m.Text, "MiB") || strings.Contains(m.Text, "Delete")) {
				t.Fatalf("stranger %s: %+v", c, m)
			}
		}
		if kb := b.rec.lastKeys(); len(kb) != 0 {
			t.Fatalf("stranger %s got buttons %v", c, kb)
		}
	}
}

// BOTP slice 3: /kill names only the fixed list's units, never a pid; /purge's days are
// bounded; a refusal of nmbd is said; a message of unknown age holds nothing.
func TestServiceActionsRefused(t *testing.T) {
	b, s := svcBed(t, "en")
	for _, c := range []string{"/kill 1", "/kill sshd", "/kill nmbd", "/kill nmb-wg extra", "/kill ../nmb-wg.service"} {
		b.clk.Advance(commandRefill)
		if text := b.one(c); !strings.Contains(text, "process number") {
			t.Errorf("%s: %q", c, text)
		}
	}
	for _, c := range []string{"/purge", "/purge 0", "/purge -3", "/purge 3651", "/purge x", "/purge 1 2"} {
		b.clk.Advance(commandRefill)
		if text := b.one(c); !strings.Contains(text, "Send /purge N") {
			t.Errorf("%s: %q", c, text)
		}
	}
	b.clk.Advance(commandRefill)
	b.say("/kill")
	if kb := b.rec.lastKeys(); len(kb) != len(botstat.Restartable()) {
		t.Fatalf("keys %v", kb)
	}
	b.clk.Advance(commandRefill)
	u := msg(bottest.ChatA, "/purge 5", time.Second)
	u.Message.Date = 0 // no age
	b.b.Handle(context.Background(), u, now(), true)
	if got := b.rec.take(); len(got) != 1 || !strings.Contains(got[0].Text, "age of this message") {
		t.Fatalf("%+v", got)
	}
	s.code = "clock_unsynced"
	tap := tapOf(t, b, s, "/purge 5", "/purge go ")
	b.press(tap, bottest.ChatA)
	if got := b.rec.take(); !strings.Contains(got[len(got)-1].Text, "not synchronised") {
		t.Fatalf("%+v", got)
	}
	if s.actions() != 1 {
		t.Fatalf("actions %d", s.actions())
	}
}

// Every language answers without a placeholder left.
func TestServiceLanguages(t *testing.T) {
	for _, lang := range secret.Languages() {
		b, _ := svcBed(t, lang)
		for _, c := range []string{"/tasks", "/kill", "/kill x", "/backup", "/purge 3", "/purge"} {
			b.clk.Advance(commandRefill)
			checkServiceAnswers(t, lang, c, b.say(c))
		}
	}
}

// checkServiceAnswers: no answer is empty or holds a placeholder, and only English says "Restart".
func checkServiceAnswers(t *testing.T, lang, c string, sent []bottest.Sent) {
	t.Helper()
	for _, m := range sent {
		if strings.ContainsAny(m.Text, "{}") || m.Text == "" || (lang != "en" && strings.Contains(m.Text, "Restart")) {
			t.Errorf("%s %s: %q", lang, c, m.Text)
		}
	}
}
