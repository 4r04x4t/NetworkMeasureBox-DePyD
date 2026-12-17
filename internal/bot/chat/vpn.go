//go:build !router

package chat

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	"nmb/internal/bot"
	"nmb/internal/bot/tg"
	"nmb/internal/bot/tgapi"
)

// VPN is the bot's link to nmb-wg (brief N-13 4.10): the status, a device added (its one-time
// QR image) and a device revoked. The wg link of the general build; nil: no /vpn.
type VPN interface {
	Status(ctx context.Context) (VPNStatus, error)
	// Add makes the device; code is "" or nmb-wg's refusal code. The PNG is never kept.
	Add(ctx context.Context, name string) (png []byte, applied bool, code string, err error)
	Delete(ctx context.Context, name string) (code string, err error)
}

// VPNStatus is what /vpn shows.
type VPNStatus struct {
	Supported  bool
	State      string // off, running, failed
	Port       int
	Total      int
	Online     int
	Forwarding bool
}

// Photos sends the QR image and deletes it later (the Telegram client).
type Photos interface {
	SendPhoto(ctx context.Context, chatID int64, png []byte, caption string, kb tgapi.Keyboard) (int64, tg.Result)
	DeleteMessage(ctx context.Context, chatID, messageID int64) tg.Result
}

// The confirmation and the life of the QR message.
const (
	confirmFor = 2 * time.Minute
	qrFor      = 5 * time.Minute
	maxPending = 8
)

// pending is an action waiting for its confirmation tap (in memory only): a /vpn add, or one
// of the service commands (services.go); kind says which, so a token works only for its own.
type pending struct {
	chat  int64
	kind  string
	name  string
	until time.Time
}

// kindVPN is the kind of a /vpn add.
const kindVPN = "vpn"

// EventVPN is the log event of a /vpn action and its outcome (codes only; never a name or a profile).
const EventVPN = "bot_vpn"

// hold keeps an action of kind for chat until its tap (any older one of the chat goes) and
// gives its token; false when too many wait.
func (b *Bot) hold(chat int64, kind, name string) (string, bool) {
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	token := hex.EncodeToString(raw[:])
	now := b.cfg.Clock.Wall()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pending == nil {
		b.pending = map[string]pending{}
	}
	for t, p := range b.pending {
		if now.After(p.until) || p.chat == chat {
			delete(b.pending, t)
		}
	}
	if len(b.pending) >= maxPending {
		return "", false
	}
	b.pending[token] = pending{chat: chat, kind: kind, name: name, until: now.Add(confirmFor)}
	return token, true
}

// take is the tap: the held action of token, once, only in its own chat, of its own kind, in
// time and from a message of known age.
func (b *Bot) take(chat int64, kind, token string, known bool) (pending, bool) {
	b.mu.Lock()
	p, ok := b.pending[token]
	delete(b.pending, token)
	b.mu.Unlock()
	if !ok || p.chat != chat || p.kind != kind || !known || b.cfg.Clock.Wall().After(p.until) {
		return pending{}, false
	}
	return p, true
}

// cmdVPN: /vpn (status), /vpn add NAME (asks to confirm), /vpn send TOKEN (the tap), /vpn del NAME.
func (b *Bot) cmdVPN(ctx context.Context, chat int64, args []string, known bool) {
	x := b.tx(chat)
	if b.cfg.VPN == nil {
		b.reply(ctx, chat, x.fill("vpn_unavailable"))
		return
	}
	switch {
	case len(args) == 0:
		b.vpnStatus(ctx, chat)
	case len(args) == 1 && (args[0] == "start" || args[0] == "stop"):
		b.confirm(ctx, chat, kindVPNAct, args[0], known, x.fill("vpn_act_confirm", "{action}", args[0]), "/vpn go ")
	case len(args) == 2 && args[0] == argGo:
		p, ok := b.take(chat, kindVPNAct, args[1], known)
		if !ok {
			b.reply(ctx, chat, x.fill("confirm_expired"))
			return
		}
		b.p3Actions(ctx, chat, func(pl P3ActionLink) {
			d, err := pl.VPNAct(ctx, p.name)
			b.done(ctx, chat, kindVPNAct, d, err, x.fill("vpn_act_done", "{action}", p.name))
		})
	case len(args) == 2 && args[0] == "add" && validName(args[1]):
		b.vpnConfirm(ctx, chat, args[1], known)
	case len(args) == 2 && args[0] == "send":
		b.vpnSend(ctx, chat, args[1], known)
	case len(args) == 2 && args[0] == "del" && validName(args[1]):
		b.vpnDelete(ctx, chat, args[1])
	default:
		b.reply(ctx, chat, x.fill("vpn_usage"))
	}
}

func (b *Bot) vpnStatus(ctx context.Context, chat int64) {
	x := b.tx(chat)
	st, err := b.cfg.VPN.Status(ctx)
	switch {
	case err != nil:
		b.reply(ctx, chat, x.fill("vpn_unavailable"))
		return
	case !st.Supported:
		b.reply(ctx, chat, x.fill("vpn_unsupported"))
		return
	}
	state := map[string]string{"running": "vpn_state_running", "failed": "vpn_state_failed"}[st.State]
	if state == "" {
		state = "vpn_state_off"
	}
	fwd := "vpn_fwd_off"
	if st.Forwarding {
		fwd = "vpn_fwd_on"
	}
	text := x.fill("vpn_status", "{state}", x.fill(state), "{port}", strconv.Itoa(st.Port),
		"{total}", strconv.Itoa(st.Total), "{online}", strconv.Itoa(st.Online), "{fwd}", x.fill(fwd))
	if line := b.ovpnLine(ctx, x); line != "" {
		text += "\n" + line // package BOTP: OpenVPN beside WireGuard, as Python's /vpn
	}
	b.reply(ctx, chat, text)
}

// vpnConfirm asks for a tap first: the image holds a private key (brief N-13 4.10).
func (b *Bot) vpnConfirm(ctx context.Context, chat int64, name string, known bool) {
	x := b.tx(chat)
	if !known {
		b.reply(ctx, chat, x.fill("age_unknown"))
		return
	}
	token, ok := b.hold(chat, kindVPN, name)
	if !ok {
		b.reply(ctx, chat, x.fill("slow_down"))
		return
	}
	b.replyKB(ctx, chat, x.fill("vpn_confirm", "{device}", name), tgapi.Keyboard{{x.button("vpn_send_btn", "/vpn send "+token)}})
}

// vpnSend is the tap: the device is made, its QR goes to this chat once, protected, and is
// deleted after qrFor; if it cannot be sent the device is revoked again.
func (b *Bot) vpnSend(ctx context.Context, chat int64, token string, known bool) {
	x := b.tx(chat)
	p, ok := b.take(chat, kindVPN, token, known)
	if !ok {
		b.reply(ctx, chat, x.fill("vpn_expired"))
		return
	}
	png, applied, code, err := b.cfg.VPN.Add(ctx, p.name)
	defer clear(png)
	if b.vpnRefused(ctx, chat, code, err) {
		return
	}
	var id int64
	r := tg.Result{Outcome: tg.BadAnswer}
	if b.cfg.Photos != nil {
		id, r = b.cfg.Photos.SendPhoto(ctx, chat, png, x.fill("vpn_qr_caption", "{device}", p.name),
			tgapi.Keyboard{{x.button("vpn_revoke_btn", "/vpn del "+p.name)}})
	}
	b.cfg.Log.Emit(bot.LevelInfo, EventVPN, bot.Code("action", "add"), bot.Code("outcome", string(r.Outcome)))
	if r.Outcome != tg.OK {
		_, _ = b.cfg.VPN.Delete(ctx, p.name)
		b.reply(ctx, chat, x.fill("vpn_photo_failed"))
		return
	}
	if !applied {
		b.reply(ctx, chat, x.fill("vpn_added_off"))
	}
	b.follow.Add(1)
	go func() {
		defer b.follow.Done()
		_ = b.cfg.Clock.Sleep(ctx, qrFor) // the bot's end deletes it at once
		dctx, cancel := b.cfg.Clock.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		_ = b.cfg.Photos.DeleteMessage(dctx, chat, id)
	}()
}

func (b *Bot) vpnDelete(ctx context.Context, chat int64, name string) {
	code, err := b.cfg.VPN.Delete(ctx, name)
	if b.vpnRefused(ctx, chat, code, err) {
		return
	}
	b.cfg.Log.Emit(bot.LevelInfo, EventVPN, bot.Code("action", "delete"))
	b.reply(ctx, chat, b.tx(chat).fill("vpn_revoked", "{device}", name))
}

// vpnRefused says a refusal of nmb-wg; false: none.
func (b *Bot) vpnRefused(ctx context.Context, chat int64, code string, err error) bool {
	x := b.tx(chat)
	key := map[string]string{"": "", "exists": "vpn_exists", "full": "vpn_full", "not_found": "vpn_not_found",
		"not_configured": "vpn_no_endpoint"}[code]
	switch {
	case err != nil:
		b.reply(ctx, chat, x.fill("vpn_unavailable"))
	case code == "":
		return false
	case key != "":
		b.reply(ctx, chat, x.fill(key))
	default:
		b.reply(ctx, chat, x.fill("vpn_failed", "{code}", codeText(code)))
	}
	return true
}

// codeText keeps a code to [a-z_], so nothing nmb-wg wrote reaches the chat as text.
func codeText(s string) string {
	if len(s) > 32 || strings.Trim(s, "abcdefghijklmnopqrstuvwxyz_") != "" {
		return "?"
	}
	return s
}

// validName: nmb-wg's name32 (1-32 of a-z 0-9 _ -, first a letter or digit).
func validName(s string) bool {
	if len(s) == 0 || len(s) > 32 || s[0] == '_' || s[0] == '-' {
		return false
	}
	return strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789_-") == ""
}
