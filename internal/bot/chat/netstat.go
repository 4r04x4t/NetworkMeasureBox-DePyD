//go:build !router

package chat

import (
	"context"
	"strconv"
	"strings"
	"time"

	"nmb/internal/botstat"
)

// Package BOTP slice 2: the network and service state commands of Python's bot, read from
// nmbd's status summaries (internal/botstat). They only read; the web page changes these
// services. Python's names: /wifi (/wlan), /adblock (/pihole, /sinkhole), /dyndns (/duckdns),
// /drivers (/driver); /wireguard and /pivpn are /vpn, which adds OpenVPN's line.

// StatusReader is a link that can ask for the status summaries (nmbdctl.Link).
type StatusReader interface {
	Wifi(ctx context.Context) (botstat.Wifi, error)
	VPNStatus(ctx context.Context) (botstat.VPN, error)
	Adblock(ctx context.Context) (botstat.Adblock, error)
	Dyndns(ctx context.Context) (botstat.Dyndns, error)
	Drivers(ctx context.Context) (botstat.Drivers, error)
}

// word is a state code in the chat's words; a code without text is shown as it is (the
// summaries hold only code-shaped words).
func (x *Texts) word(code string) string {
	if t, ok := x.t["st."+code]; ok {
		return t
	}
	return code
}

// status runs read on the link when it has the summaries and answers with its text, or that
// nmbd cannot be reached.
func (b *Bot) status(ctx context.Context, chat int64, read func(StatusReader) (string, error)) {
	x := b.tx(chat)
	sr, ok := b.cfg.Nmbd.(StatusReader)
	if !ok {
		b.reply(ctx, chat, x.fill("nmbd_unreachable"))
		return
	}
	text, err := read(sr)
	if err != nil {
		b.reply(ctx, chat, x.fill("nmbd_unreachable"))
		return
	}
	b.reply(ctx, chat, text)
}

func (b *Bot) cmdWifi(ctx context.Context, chat int64, _ []string, _ bool) {
	x := b.tx(chat)
	b.status(ctx, chat, func(sr StatusReader) (string, error) {
		w, err := sr.Wifi(ctx)
		if err != nil {
			return "", err
		}
		text := x.fill("wifi_head", "{state}", x.word(w.State), "{radios}", strconv.Itoa(w.Radios))
		if w.Station != "" {
			freq := ""
			if w.FreqMHz > 0 {
				freq = " (" + strconv.Itoa(w.FreqMHz) + " MHz)"
			}
			text += "\n" + x.fill("wifi_station", "{state}", x.word(w.Station), "{freq}", freq)
		}
		return text, nil
	})
}

func (b *Bot) cmdAdblock(ctx context.Context, chat int64, args []string, known bool) {
	x := b.tx(chat)
	if len(args) == 2 && args[0] == argGo {
		p, ok := b.take(chat, kindAdblock, args[1], known)
		if !ok {
			b.reply(ctx, chat, x.fill("confirm_expired"))
			return
		}
		b.p3Actions(ctx, chat, func(pl P3ActionLink) {
			d, err := pl.AdblockAct(ctx, p.name)
			b.done(ctx, chat, kindAdblock, d, err, x.fill("adblock_action_done", "{action}", p.name))
		})
		return
	}
	if len(args) == 1 && (args[0] == "on" || args[0] == "off" || args[0] == "update") {
		b.confirm(ctx, chat, kindAdblock, args[0], known, x.fill("adblock_confirm", "{action}", args[0]), "/adblock go ")
		return
	}
	b.status(ctx, chat, func(sr StatusReader) (string, error) {
		a, err := sr.Adblock(ctx)
		return x.fill("adblock_status", "{state}", x.word(a.State), "{lists}", strconv.Itoa(a.Lists)), err
	})
}

func (b *Bot) cmdDyndns(ctx context.Context, chat int64, args []string, known bool) {
	x := b.tx(chat)
	if len(args) == 2 && args[0] == argGo {
		p, ok := b.take(chat, kindDyndns, args[1], known)
		if !ok {
			b.reply(ctx, chat, x.fill("confirm_expired"))
			return
		}
		b.p3Actions(ctx, chat, func(pl P3ActionLink) {
			d, err := pl.DyndnsAct(ctx, p.name)
			b.done(ctx, chat, kindDyndns, d, err, x.fill("dyndns_action_done", "{action}", p.name))
		})
		return
	}
	if len(args) == 1 && (args[0] == "on" || args[0] == "off" || args[0] == "update") {
		b.confirm(ctx, chat, kindDyndns, args[0], known, x.fill("dyndns_confirm", "{action}", args[0]), "/dyndns go ")
		return
	}
	b.status(ctx, chat, func(sr StatusReader) (string, error) {
		d, err := sr.Dyndns(ctx)
		if err != nil || !d.Enabled {
			return x.fill("dyndns_off"), err
		}
		result, at := Unknown, Unknown
		if d.Result != "" {
			result = x.word(d.Result)
		}
		if d.LastTS > 0 {
			at = stamp(time.Unix(d.LastTS, 0))
		}
		provider := d.Provider
		if provider == "" {
			provider = Unknown
		}
		return x.fill("dyndns_status", "{provider}", provider, "{result}", result, "{time}", at), nil
	})
}

func (b *Bot) cmdDrivers(ctx context.Context, chat int64, _ []string, _ bool) {
	x := b.tx(chat)
	b.status(ctx, chat, func(sr StatusReader) (string, error) {
		d, err := sr.Drivers(ctx)
		if !d.Known {
			return x.fill("drivers_unknown"), err
		}
		return x.fill("drivers_status", "{fw}", strconv.Itoa(d.MissingFirmware), "{dev}", strconv.Itoa(d.Unbound)) + ifaceLines(d.Ifaces), err
	})
}

// ovpnLine is OpenVPN's line under /vpn; "" when nmbd has no summary.
func (b *Bot) ovpnLine(ctx context.Context, x *Texts) string {
	sr, ok := b.cfg.Nmbd.(StatusReader)
	if !ok {
		return ""
	}
	v, err := sr.VPNStatus(ctx)
	if err != nil {
		return ""
	}
	port := Unknown
	if v.OpenVPN.Port > 0 {
		port = strconv.FormatInt(v.OpenVPN.Port, 10)
	}
	return x.fill("vpn_ovpn", "{state}", x.word(v.OpenVPN.State), "{port}", port, "{peers}", strconv.Itoa(v.OpenVPN.Peers))
}

// ifaceLines are the interfaces under /drivers, one a line: name, driver ("–" none), bus and ids
// (package GAPS-4; names and ids only, the same in every language).
func ifaceLines(ifaces []botstat.DriverIface) string {
	var b strings.Builder
	for _, i := range ifaces {
		drv := i.Driver
		if drv == "" {
			drv = "–"
		}
		b.WriteString("\n" + i.Name + ": " + drv)
		if i.Bus != "" {
			b.WriteString(" (" + strings.TrimSpace(i.Bus+" "+i.IDs) + ")")
		}
	}
	return b.String()
}
