//go:build !router

package chat

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"nmb/internal/bot/bottest"
	"nmb/internal/bot/nmbdctl"
	"nmb/internal/bot/secret"
	"nmb/internal/bot/tg"
	"nmb/internal/botstat"
)

type reportNmbd struct {
	Nmbd
	window, lang string
	err          error
}

func (r *reportNmbd) Report(_ context.Context, window, lang string) ([]byte, string, error) {
	r.window, r.lang = window, lang
	return []byte("<html>"), "nmb-dossier_x.html", r.err
}

type docSender struct {
	Sender
	texts []string
	name  string
}

func (d *docSender) SendMessage(_ context.Context, _ int64, text string) tg.Result {
	d.texts = append(d.texts, text)
	return tg.Result{Outcome: tg.OK}
}

func (d *docSender) SendDocument(_ context.Context, _ int64, name, _ string, _ []byte) tg.Result {
	d.name = name
	return tg.Result{Outcome: tg.OK}
}

// /report asks nmbd for the window in the chat's language and sends the file; a bad window is
// refused before nmbd is asked.
func TestReportCommand(t *testing.T) {
	x, err := LoadTexts("de", "box")
	if err != nil {
		t.Fatal(err)
	}
	n, s := &reportNmbd{}, &docSender{}
	b := &Bot{cfg: Config{Nmbd: n, Send: s, Texts: x}}
	b.cmdReport(context.Background(), 1, []string{"7D"}, true)
	if n.window != "7d" || n.lang != "de" || s.name != "nmb-dossier_x.html" {
		t.Fatalf("%+v %+v", n, s)
	}
	n2 := &reportNmbd{}
	b = &Bot{cfg: Config{Nmbd: n2, Send: s, Texts: x}}
	b.cmdReport(context.Background(), 1, []string{"2h"}, true)
	if n2.window != "" || s.texts[len(s.texts)-1] != x.fill("report_args") {
		t.Fatal("bad window not refused")
	}
}

type diagNmbd struct {
	Nmbd
	asked int
	err   error
}

func (d *diagNmbd) Diagnostics(context.Context) ([]byte, string, error) {
	d.asked++
	return []byte("# diag"), "nmb-diagnostics.md", d.err
}

func (d *diagNmbd) LLM(context.Context) ([]byte, string, error) {
	d.asked++
	return []byte("# llm"), "nmb-llm-summary.md", d.err
}

// GAPS-4 and LLMB: /diag sends nmbd's diagnostics, /ai and /llm the fresh summary for an AI
// helper, each as a file; a failed one says so and sends nothing.
func TestDiagCommand(t *testing.T) {
	x, err := LoadTexts("hu", "box")
	if err != nil {
		t.Fatal(err)
	}
	for cmd, name := range map[string]string{"diag": "nmb-diagnostics.md", "ai": "nmb-llm-summary.md", "llm": "nmb-llm-summary.md"} {
		n, s := &diagNmbd{}, &docSender{}
		b := &Bot{cfg: Config{Nmbd: n, Send: s, Texts: x}}
		commands()[cmd](b, context.Background(), 1, []string{"auto"}, true)
		if n.asked != 1 || s.name != name || len(s.texts) != 0 {
			t.Fatalf("/%s: %+v %+v", cmd, n, s)
		}
	}
	n, s := &diagNmbd{err: errors.New("no")}, &docSender{}
	b := &Bot{cfg: Config{Nmbd: n, Send: s, Texts: x}}
	b.cmdDiag(context.Background(), 1, nil, true)
	if s.name != "" || len(s.texts) != 1 || s.texts[0] != x.fill("diag_failed") {
		t.Fatalf("failed diagnostics: %+v", s)
	}
	s = &docSender{}
	b = &Bot{cfg: Config{Nmbd: n, Send: s, Texts: x}}
	b.cmdLLM(context.Background(), 1, nil, true)
	if s.name != "" || len(s.texts) != 1 {
		t.Fatalf("failed summary: %+v", s)
	}
}

// The daily report (package B11) asks nmbd for the window "day" and sends every chat the file;
// a failed dossier sends nothing and reports false.
func TestDailyReport(t *testing.T) {
	x, err := LoadTexts("en", "box")
	if err != nil {
		t.Fatal(err)
	}
	n, s := &reportNmbd{}, &docSender{}
	b := &Bot{cfg: Config{Nmbd: n, Send: s, Texts: x}}
	if !b.DailyReport(context.Background(), []int64{1, 2}, "2026-12-02") || n.window != "day" || s.name != "nmb-dossier_x.html" {
		t.Fatalf("%+v %+v", n, s)
	}
	if !strings.Contains(x.fill("report_daily_caption", "{date}", "2026-12-02"), "2026-12-02") {
		t.Fatal("caption without the day")
	}
	bad := &Bot{cfg: Config{Nmbd: &reportNmbd{err: errors.New("x")}, Send: &docSender{}, Texts: x}}
	if bad.DailyReport(context.Background(), []int64{1}, "2026-12-02") {
		t.Fatal("a failed dossier counted as sent")
	}
}

// BOTP slice 1: /sla explains the verdict with the report's thresholds; /dossier is /report;
// the commands without a native feature say so, take no argument as an order, and name only
// the table's command (never the text the person sent).
func TestParityMeasuring(t *testing.T) {
	b := newBed(t, "en")
	x, err := LoadTexts("en", "Box")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"/sla", "/mode auto", "/diag"} { // a stranger is only told its id
		b.b.Handle(context.Background(), msg(bottest.ChatB, c, time.Second), now(), true)
		for _, m := range b.rec.take() {
			if m.ChatID != bottest.ChatB || strings.Contains(m.Text, "99.8") || strings.Contains(m.Text, "diagnostics") {
				t.Fatalf("stranger %s: %+v", c, m)
			}
		}
		b.clk.Advance(10 * time.Minute)
	}
	if text := b.one("/sla"); !strings.Contains(text, "99.8 %") || !strings.Contains(text, "2.5 %") || !strings.Contains(text, "60 %") {
		t.Errorf("sla: %q", text)
	}
	b.clk.Advance(commandRefill)
	if text := b.one("/dossier 2h"); text != x.fill("report_args") {
		t.Errorf("dossier: %q", text)
	}
	for _, c := range []string{"/ai", "/diag", "/llm", "/LLM auto"} { // this nmbd cannot make diagnostics
		b.clk.Advance(commandRefill)
		if text := b.one(c); text != x.fill("diag_failed") {
			t.Errorf("%s: %q", c, text)
		}
	}
	if b.n.runs != 0 {
		t.Errorf("a refused command reached nmbd: %d runs", b.n.runs)
	}
}

// statNmbd is the fake nmbd with the status summaries (package BOTP slice 2).
type statNmbd struct {
	*fakeNmbd
	fail bool
	w    botstat.Wifi
	v    botstat.VPN
	a    botstat.Adblock
	d    botstat.Dyndns
	dr   botstat.Drivers
}

func (s *statNmbd) err() error {
	if s.fail {
		return nmbdctl.ErrUnreachable
	}
	return nil
}
func (s *statNmbd) Wifi(context.Context) (botstat.Wifi, error)       { return s.w, s.err() }
func (s *statNmbd) VPNStatus(context.Context) (botstat.VPN, error)   { return s.v, s.err() }
func (s *statNmbd) Adblock(context.Context) (botstat.Adblock, error) { return s.a, s.err() }
func (s *statNmbd) Dyndns(context.Context) (botstat.Dyndns, error)   { return s.d, s.err() }
func (s *statNmbd) Drivers(context.Context) (botstat.Drivers, error) { return s.dr, s.err() }

// statBed is a bed whose nmbd has the summaries.
func statBed(t *testing.T, lang string) (*bed, *statNmbd) {
	b := newBed(t, lang)
	s := &statNmbd{fakeNmbd: b.n, w: botstat.Wifi{State: "ok", Radios: 1, Station: "connected", FreqMHz: 5180},
		v: botstat.VPN{OpenVPN: botstat.Server{State: "running", Port: 1194, Peers: 2}}, a: botstat.Adblock{State: "on", Lists: 4},
		d: botstat.Dyndns{Enabled: true, Provider: "duckdns", Result: "nochange", LastTS: now().Unix()}, dr: botstat.Drivers{Known: true, MissingFirmware: 1, Unbound: 2}}
	b.b.cfg.Nmbd = s
	return b, s
}

// BOTP slice 2: /wifi, /adblock, /dyndns, /drivers and their Python names answer nmbd's
// summaries in words; nmbd silent: said so; a stranger gets none of it.
func TestNetStatus(t *testing.T) {
	b, s := statBed(t, "en")
	for c, want := range map[string]string{
		"/wifi": "Wi-Fi: working; radios: 1\nThe box's own connection: connected (5180 MHz)", "/wlan": "Wi-Fi: working",
		"/adblock": "Ad blocker: on; lists on: 4", "/pihole": "Ad blocker", "/sinkhole": "Ad blocker",
		"/dyndns": "DynDNS: on (duckdns); last update: address unchanged, " + stamp(now()), "/duckdns": "DynDNS: on",
		"/drivers": "missing firmware files: 1; devices without a driver: 2", "/driver": "Drivers:",
	} {
		b.clk.Advance(commandRefill)
		if text := b.one(c); !strings.Contains(text, want) {
			t.Errorf("%s: %q", c, text)
		}
	}
	s.d, s.dr, s.w = botstat.Dyndns{}, botstat.Drivers{}, botstat.Wifi{State: "unavailable"}
	for c, want := range map[string]string{"/dyndns": "DynDNS: off", "/drivers": "not there yet", "/wifi": "did not answer; radios: 0"} {
		b.clk.Advance(commandRefill)
		if text := b.one(c); !strings.Contains(text, want) {
			t.Errorf("%s: %q", c, text)
		}
	}
	s.fail = true
	for _, c := range []string{"/wifi", "/adblock", "/dyndns", "/drivers"} {
		b.clk.Advance(commandRefill)
		if text := b.one(c); text != b.b.tx(bottest.ChatA).fill("nmbd_unreachable") {
			t.Errorf("%s silent: %q", c, text)
		}
		b.b.Handle(context.Background(), msg(bottest.ChatB, c, time.Second), now(), true)
		for _, m := range b.rec.take() {
			if m.ChatID != bottest.ChatB || strings.Contains(m.Text, "Wi-Fi") || strings.Contains(m.Text, "DynDNS") {
				t.Fatalf("stranger %s: %+v", c, m)
			}
		}
	}
	plain := newBed(t, "en") // an nmbd link without the summaries
	if text := plain.one("/wifi"); !strings.Contains(text, plain.b.tx(bottest.ChatA).fill("nmbd_unreachable")) {
		t.Errorf("no summaries: %q", text)
	}
}

// Every language answers the summaries without a placeholder left or an English state word.
func TestNetStatusLanguages(t *testing.T) {
	for _, lang := range secret.Languages() {
		b, _ := statBed(t, lang)
		for _, c := range []string{"/wifi", "/adblock", "/dyndns", "/drivers"} {
			b.clk.Advance(commandRefill)
			text := b.one(c)
			if strings.ContainsAny(text, "{}") || (lang != "en" && (strings.Contains(text, "working") || strings.Contains(text, "unchanged"))) {
				t.Errorf("%s %s: %q", lang, c, text)
			}
		}
	}
}

// GAPS-4 item 6: /drivers lists the interfaces, one a line.
func TestIfaceLines(t *testing.T) {
	got := ifaceLines([]botstat.DriverIface{{Name: "eth0", Bus: "pci", IDs: "10ec:8168", Driver: "r8169"}, {Name: "wlan0", Bus: "usb"}, {Name: "x"}})
	if got != "\neth0: r8169 (pci 10ec:8168)\nwlan0: – (usb)\nx: –" {
		t.Fatalf("%q", got)
	}
}
