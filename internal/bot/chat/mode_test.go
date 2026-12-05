//go:build !router

package chat

import (
	"context"
	"strings"
	"testing"

	"nmb/internal/bot/bottest"
	"nmb/internal/botstat"
)

// modeNmbd is the fake nmbd with the mode verbs (package MODE-AUTO).
type modeNmbd struct {
	*fakeNmbd
	chosen, kept []string
	code         string
}

func (m *modeNmbd) Mode(context.Context) (botstat.Mode, error) {
	return botstat.Mode{Known: true, Active: "standalone", Choice: "auto", Reason: "router_missing", WaitS: 42}, nil
}

func (m *modeNmbd) ChooseMode(_ context.Context, c string) (botstat.ModeDone, error) {
	m.chosen = append(m.chosen, c)
	if m.code != "" {
		return botstat.ModeDone{Code: m.code}, nil
	}
	return botstat.ModeDone{Done: true, ChangeID: "0a1b", ConfirmBy: 1}, nil
}

func (m *modeNmbd) KeepMode(_ context.Context, id string) (botstat.ModeDone, error) {
	m.kept = append(m.kept, id)
	return botstat.ModeDone{Done: true}, nil
}

// /mode shows the mode with the reason; a choice waits for its tap; the tap sets it and offers
// Keep; Keep keeps it; a stranger and a bad word change nothing.
func TestModeCommand(t *testing.T) {
	b := newBed(t, "en")
	m := &modeNmbd{fakeNmbd: b.n}
	b.b.cfg.Nmbd = m
	if text := b.one("/mode"); !strings.Contains(text, "Network mode: standalone; setting: automatic") || !strings.Contains(text, "42 s") {
		t.Fatalf("status %q", text)
	}
	b.clk.Advance(commandRefill)
	if text := b.one("/mode bridge"); !strings.Contains(text, "/mode auto") || len(m.chosen) != 0 {
		t.Fatalf("bad word %q %v", text, m.chosen)
	}
	b.clk.Advance(commandRefill)
	b.say("/mode router")
	kb := b.rec.lastKeys()
	if len(kb) != 1 || !strings.HasPrefix(kb[0][0].Data, "/mode go ") || len(m.chosen) != 0 {
		t.Fatalf("no confirm step: %v %v", kb, m.chosen)
	}
	b.press(kb[0][0].Data, bottest.ChatB)
	if len(m.chosen) != 0 {
		t.Fatal("a stranger's tap was taken")
	}
	b.press(kb[0][0].Data, bottest.ChatA)
	keep := b.rec.lastKeys()
	if len(m.chosen) != 1 || m.chosen[0] != "router" || len(keep) != 1 || keep[0][0].Data != "/mode keep 0a1b" {
		t.Fatalf("chosen %v keys %v", m.chosen, keep)
	}
	checkKeepAndRefusal(t, b, m, keep[0][0].Data)
}

// checkKeepAndRefusal: Keep keeps the change; nmbd's refusal of the next one is said.
func checkKeepAndRefusal(t *testing.T, b *bed, m *modeNmbd, keepData string) {
	t.Helper()
	b.press(keepData, bottest.ChatA)
	if got := b.rec.take(); len(m.kept) != 1 || !strings.Contains(got[len(got)-1].Text, "Kept") {
		t.Fatalf("kept %v %+v", m.kept, got)
	}
	m.code = "confirm_pending"
	b.clk.Advance(commandRefill)
	b.say("/mode auto")
	b.press(b.rec.lastKeys()[0][0].Data, bottest.ChatA)
	if got := b.rec.take(); !strings.Contains(got[len(got)-1].Text, "confirm_pending") && !strings.Contains(got[len(got)-1].Text, "refused") {
		t.Fatalf("refusal %+v", got)
	}
}
