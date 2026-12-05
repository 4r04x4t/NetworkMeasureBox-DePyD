//go:build !router

package chat

import (
	"context"
	"strings"
	"testing"
	"time"

	"nmb/internal/bot/bottest"
	"nmb/internal/bot/nmbdctl"
	"nmb/internal/bot/secret"
	"nmb/internal/botstat"
)

// healNmbd is the fake nmbd with the self-heal verbs (package HEAL slice 3).
type healNmbd struct {
	*fakeNmbd
	h    botstat.Heal
	asks []botstat.HealArgs
	err  error
}

func (s *healNmbd) Heal(context.Context) (botstat.Heal, error) { return s.h, s.err }
func (s *healNmbd) HealRequest(_ context.Context, a botstat.HealArgs) (botstat.HealAnswer, error) {
	s.asks = append(s.asks, a)
	return botstat.HealAnswer{ID: "0123456789abcdef"}, s.err
}

func healBed(t *testing.T, lang string) (*bed, *healNmbd) {
	b := newBed(t, lang)
	s := &healNmbd{fakeNmbd: b.n, h: botstat.Heal{Helper: "ok", Checked: now().Unix(), Units: 6, Failed: []string{"nmb-bot.service"},
		Files:  []botstat.HealFile{{File: "bot-settings.conf", State: "ok", Good: true}, {File: "box-settings.conf", State: "broken", Good: true}},
		AutoOn: true, AutoN: 3, AutoMin: 10, Nmbd: "active", Rollback: "none",
		Steps: []botstat.HealStep{{At: now().Unix(), Tier: 2, Action: "settings_restore", Target: "box-settings.conf", By: "bot", Result: "done"}}}}
	b.b.cfg.Nmbd = s
	return b, s
}

// HEAL: /heal shows the summary, /audit asks for an audit, /repair NAME asks for a restart or a
// restore; without a name it lists what needs repair. The old "not in this version" is gone.
func TestHealCommands(t *testing.T) {
	b, s := healBed(t, "en")
	text := b.one("/heal")
	for _, want := range []string{"helper working", "failed: nmb-bot.service", "box-settings.conf: broken", "after 3 failures in 10 min", "settings_restore box-settings.conf: done"} {
		if !strings.Contains(text, want) {
			t.Errorf("/heal lacks %q: %q", want, text)
		}
	}
	b.clk.Advance(commandRefill)
	if text := b.one("/repair"); !strings.Contains(text, "nmb-bot.service, box-settings.conf") {
		t.Errorf("/repair: %q", text)
	}
	for c, want := range map[string]botstat.HealArgs{
		"/audit":                    {Action: "audit"},
		"/repair nmb-bot":           {Action: "restart", Target: "nmb-bot.service"},
		"/repair NMB-NETD.service":  {Action: "restart", Target: "nmb-netd.service"},
		"/repair box-settings.conf": {Action: "settings_restore", Target: "box-settings.conf"},
	} {
		b.clk.Advance(commandRefill)
		s.asks = nil
		if text := b.one(c); !strings.Contains(text, "Request sent") || len(s.asks) != 1 || s.asks[0] != want {
			t.Errorf("%s: %q %+v", c, text, s.asks)
		}
	}
}

// HEAL refusals: a name not of the form never reaches nmbd; nmbd's refusal is said as such, a
// silent nmbd as unreachable, a stranger gets no request sent, a missing helper is named.
func TestHealRefusals(t *testing.T) {
	b, s := healBed(t, "en")
	x := b.b.tx(bottest.ChatA)
	for _, c := range []string{"/repair ../etc/passwd", "/repair /usr/bin/nmbd", "/repair a;b"} {
		b.clk.Advance(commandRefill)
		s.asks = nil
		if text := b.one(c); text != x.fill("heal_refused") || len(s.asks) != 0 {
			t.Errorf("%s: %q %+v", c, text, s.asks)
		}
	}
	s.err = &nmbdctl.Refused{Reason: "refused"}
	b.clk.Advance(commandRefill)
	if text := b.one("/repair sshd"); text != x.fill("heal_refused") {
		t.Errorf("nmbd refused: %q", text)
	}
	s.err = nmbdctl.ErrUnreachable
	b.clk.Advance(commandRefill)
	if text := b.one("/heal"); text != x.fill("nmbd_unreachable") {
		t.Errorf("silent: %q", text)
	}
	s.err = nil
	b.b.Handle(context.Background(), msg(bottest.ChatB, "/repair nmb-bot", time.Second), now(), true)
	for _, m := range b.rec.take() {
		if m.ChatID != bottest.ChatB || strings.Contains(m.Text, "Request sent") {
			t.Fatalf("stranger: %+v", m)
		}
	}
	s.h = botstat.Heal{Helper: "missing"}
	b.clk.Advance(commandRefill)
	if text := b.one("/heal"); text != x.fill("heal_helper_missing") {
		t.Errorf("missing helper: %q", text)
	}
}

// Every language answers /heal without a placeholder left or an English state word.
func TestHealLanguages(t *testing.T) {
	for _, lang := range secret.Languages() {
		b, _ := healBed(t, lang)
		for _, c := range []string{"/heal", "/repair", "/audit"} {
			b.clk.Advance(commandRefill)
			text := b.one(c)
			if strings.ContainsAny(text, "{}") || (lang != "en" && (strings.Contains(text, "working") || strings.Contains(text, "broken") || strings.Contains(text, "Request sent"))) {
				t.Errorf("%s %s: %q", lang, c, text)
			}
		}
	}
}
