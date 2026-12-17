//go:build !router

package chat

import (
	"context"
	"io"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"nmb/internal/bot/bottest"
	"nmb/internal/bot/nmbdctl"
	"nmb/internal/bot/secret"
	"nmb/internal/bot/tgapi"
)

// Brief S-11 4.9: every language has every key of English with the same placeholders, every
// text is valid UTF-8 and short enough, and every language of the secret file has texts.
func TestTextsComplete(t *testing.T) {
	all, err := allTexts()
	if err != nil {
		t.Fatal(err)
	}
	en := all["en"]
	for _, lang := range secret.Languages() {
		x, ok := all[lang]
		if !ok {
			t.Errorf("no texts for %s", lang)
			continue
		}
		for k, v := range en {
			w, ok := x[k]
			if !ok || w == "" || !utf8.ValidString(w) {
				t.Errorf("%s lacks %s", lang, k)
				continue
			}
			if p, q := placeholders(v), placeholders(w); !slices.Equal(p, q) {
				t.Errorf("%s %s: placeholders %v, English %v", lang, k, q, p)
			}
		}
		if len(x) != len(en) {
			t.Errorf("%s has %d keys, English %d", lang, len(x), len(en))
		}
	}
	if len(all) != len(secret.Languages()) {
		t.Errorf("%d languages in the texts", len(all))
	}
}

func placeholders(s string) []string {
	var out []string
	for {
		i := strings.Index(s, "{")
		if i < 0 {
			break
		}
		j := strings.Index(s[i:], "}")
		if j < 0 {
			break
		}
		out = append(out, s[i:i+j+1])
		s = s[i+j+1:]
	}
	slices.Sort(out)
	return out
}

// Every command answers in every language without a placeholder left over.
func TestAnswersInEveryLanguage(t *testing.T) {
	for _, lang := range secret.Languages() {
		b := newBed(t, lang)
		b.n.rows = []nmbdctl.SpeedRow{{ID: 1, TS: now().UnixMilli(), Status: "ok", Engine: "ookla", DownBps: ptr(1e6)}}
		b.n.outages = []nmbdctl.OutageRow{{ID: 1, StartTS: 1, EndTS: 2, DurationMs: 1}}
		for _, c := range []string{"/help", "/status", "/results", "/outages", "/nope", "/test x y", "/ping", "/lang", "/lang xx", "/sla", "/mode auto", "/diag", "/dossier 2h"} {
			b.clk.Advance(commandRefill) // past the budget
			text := b.one(c)
			if strings.ContainsAny(text, "{}") {
				t.Errorf("%s %s: %q", lang, c, text)
			}
		}
		if lang != "en" && b.one("/help") == newBed(t, "en").one("/help") {
			t.Errorf("%s: help is English", lang)
		}
	}
}

func TestLanguageOf(t *testing.T) {
	for in, want := range map[string]string{"de": "de", "pt-BR": "pt_br", "pt-PT": "pt", "en-GB": "en", "xx": "en", "": "en", "zh-hans": "zh"} {
		if got := languageOf(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

// The command table holds Python's daily commands.
func TestCommandTable(t *testing.T) {
	want := []string{"adblock", "ai", "audit", "backup", "diag", "donate", "dossier", "driver", "drivers", "duckdns", "dyndns", "heal", "help", "htop", "kill", "lang", "language", "last", "llm", "menu", "mode", "outages", "pihole", "ping", "pivpn", "ps", "purge", "reboot", "repair", "report", "results", "sinkhole", "sla", "speed", "speedtest", "start", "status", "support", "tasks", "test", "top", "users", "vpn", "wifi", "wireguard", "wlan"}
	if got := Commands(); !slices.Equal(got, want) {
		t.Fatalf("commands %v", got)
	}
}

// memLangs is a Languages in memory.
type memLangs struct {
	m    map[int64]string
	fail bool
}

func (l *memLangs) Get(chat int64) (string, bool) { v, ok := l.m[chat]; return v, ok }

func (l *memLangs) Set(chat int64, lang string) error {
	if l.fail {
		return io.ErrClosedPipe
	}
	l.m[chat] = lang
	return nil
}

// S-11h: /ping lists each target's last minute with Python's buttons; "--" never reads as 0.
func TestPing(t *testing.T) {
	b := newBed(t, "en")
	b.n.pingOK = true
	if text := b.one("/ping"); !strings.Contains(text, "no minute yet") {
		t.Fatalf("empty: %q", text)
	}
	b.rec.lastKeys()
	b.n.ping = []nmbdctl.PingRow{
		{Addr: netip.MustParseAddr("192.0.2.1"), Measured: true, Sent: 120, Lost: 6, AvgUs: ptr(12_345)},
		{Addr: netip.MustParseAddr("2001:db8::1"), Measured: true, Sent: 3, Lost: 3},
	}
	text := b.one("/ping")
	for _, want := range []string{"192.0.2.1: 12.3 ms, loss 5 %", "2001:db8::1: no answer, loss 100 %"} {
		if !strings.Contains(text, want) {
			t.Errorf("ping lacks %q:\n%s", want, text)
		}
	}
	kb := b.rec.lastKeys()
	if len(kb) != 2 || kb[0][0].Data != "/ping" || kb[0][1].Data != "/test" || kb[1][1].Data != "/menu" {
		t.Errorf("buttons %+v", kb)
	}
	b.n.pingOK = false
	if text := b.one("/ping"); !strings.Contains(text, "nmbd does not answer") {
		t.Errorf("nmbd down: %q", text)
	}
}

// S-11h: /lang shows the eleven languages; /lang <code> keeps the chat's language and every
// later answer to that chat is in it; another chat keeps the box's; a failed save is said.
func TestLanguagePerChat(t *testing.T) {
	b := newBed(t, "en")
	langs := &memLangs{m: map[int64]string{}}
	b.b.cfg.Languages = langs
	b.one("/lang")
	kb := b.rec.lastKeys()
	n := 0
	for _, row := range kb {
		for _, k := range row {
			n++
			if !strings.HasPrefix(k.Data, "/lang ") {
				t.Errorf("button %+v", k)
			}
		}
	}
	if n != len(secret.Languages()) {
		t.Fatalf("%d language buttons", n)
	}
	if text := b.one("/lang de"); !strings.Contains(text, "Sprache dieses Chats: Deutsch") || langs.m[bottest.ChatA] != "de" {
		t.Fatalf("set: %q %v", text, langs.m)
	}
	if kb := b.rec.lastKeys(); len(kb) == 0 || kb[0][0].Text != "Status" {
		t.Errorf("menu after the change: %+v", kb)
	}
	if text := b.one("/help"); !strings.Contains(text, "Befehle") {
		t.Errorf("help not in German: %q", text)
	}
	if b.b.tx(bottest.ChatB) != b.b.cfg.Texts {
		t.Error("another chat lost the box's language")
	}
	if text := b.one("/lang klingon"); !strings.Contains(text, "Unbekannte Sprache") {
		t.Errorf("bad code: %q", text)
	}
	langs.fail = true
	if text := b.one("/lang fr"); !strings.Contains(text, "nicht gespeichert") {
		t.Errorf("failed save: %q", text)
	}
}

// press is a button press of from in chat with data.
func press(chat, from int64, data string) tgapi.Update {
	return tgapi.Update{ID: 2, Callback: &tgapi.Callback{ID: "77", From: &tgapi.User{ID: from}, Data: data,
		Message: &tgapi.Message{ID: 9, Chat: tgapi.Chat{ID: chat, Type: "private"}}}}
}

// S-11h: a press is the owner's only in the owner's private chat and is answered; a stranger's
// or a group's press does nothing and gets no answer; a press of an old answer starts no test.
func TestButtons(t *testing.T) {
	b := newBed(t, "en")
	ctx := context.Background()
	b.one("/help")
	if kb := b.rec.lastKeys(); len(kb) != 3 {
		t.Fatalf("menu %+v", kb)
	}
	b.b.Handle(ctx, press(bottest.ChatA, bottest.ChatA, "/status"), now(), true)
	if got := b.rec.take(); len(got) != 1 || !strings.Contains(got[0].Text, "Line: up") || !slices.Equal(b.rec.answered, []string{"77"}) {
		t.Fatalf("owner press: %+v %v", got, b.rec.answered)
	}
	for name, u := range map[string]tgapi.Update{
		"stranger": press(bottest.ChatB, bottest.ChatB, "/test"),
		"other":    press(bottest.ChatA, bottest.ChatB, "/test"),
		"bot":      {ID: 3, Callback: &tgapi.Callback{ID: "1", From: &tgapi.User{ID: bottest.ChatA, IsBot: true}, Data: "/test", Message: &tgapi.Message{Chat: tgapi.Chat{ID: bottest.ChatA, Type: "private"}}}},
		"group":    {ID: 4, Callback: &tgapi.Callback{ID: "1", From: &tgapi.User{ID: bottest.ChatA}, Data: "/test", Message: &tgapi.Message{Chat: tgapi.Chat{ID: -5, Type: "group"}}}},
		"nomsg":    {ID: 5, Callback: &tgapi.Callback{ID: "1", From: &tgapi.User{ID: bottest.ChatA}, Data: "/test"}},
	} {
		b.b.Handle(ctx, u, now(), true)
		if got := b.rec.take(); len(got) != 0 || b.n.runs != 0 || len(b.rec.answered) != 1 {
			t.Errorf("%s: %+v, runs %d, answered %v", name, got, b.n.runs, b.rec.answered)
		}
	}
	b.b.Handle(ctx, press(bottest.ChatA, bottest.ChatA, "/test"), now(), false)
	if got := b.rec.take(); len(got) != 1 || !strings.Contains(got[0].Text, "age of this message is unknown") || b.n.runs != 0 {
		t.Fatalf("old press: %+v, runs %d", got, b.n.runs)
	}
}
