//go:build !router

package chat

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/bot/bottest"
	"nmb/internal/bot/tg"
	"nmb/internal/bot/tgapi"
)

// fakeVPN is a scripted nmb-wg.
type fakeVPN struct {
	mu      sync.Mutex
	st      VPNStatus
	down    bool
	addCode string
	devices []string
	png     []byte
}

func (f *fakeVPN) Status(context.Context) (VPNStatus, error) {
	if f.down {
		return VPNStatus{}, context.Canceled
	}
	return f.st, nil
}

func (f *fakeVPN) Add(_ context.Context, name string) ([]byte, bool, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.addCode != "" {
		return nil, false, f.addCode, nil
	}
	f.devices = append(f.devices, name)
	f.png = []byte("\x89PNG qr")
	return f.png, false, "", nil
}

func (f *fakeVPN) Delete(_ context.Context, name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, d := range f.devices {
		if d == name {
			f.devices = append(f.devices[:i], f.devices[i+1:]...)
			return "", nil
		}
	}
	return "not_found", nil
}

// photos records the photos and deletions.
type photos struct {
	mu      sync.Mutex
	sent    []bottest.Sent
	deleted []int64
	fail    bool
}

func (p *photos) SendPhoto(_ context.Context, chat int64, png []byte, caption string, kb tgapi.Keyboard) (int64, tg.Result) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fail {
		return 0, tg.Result{Outcome: tg.ChatRefused}
	}
	p.sent = append(p.sent, bottest.Sent{ChatID: chat, Text: caption, Photo: append([]byte(nil), png...), Buttons: []string{kb[0][0].Data}})
	return 77, tg.Result{Outcome: tg.OK}
}

func (p *photos) DeleteMessage(_ context.Context, _, id int64) tg.Result {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deleted = append(p.deleted, id)
	return tg.Result{Outcome: tg.OK}
}

func vpnBed(t *testing.T) (*bed, *fakeVPN, *photos) {
	b := newBed(t, "en")
	v := &fakeVPN{st: VPNStatus{Supported: true, State: "running", Port: 51820, Total: 2, Online: 1}}
	p := &photos{}
	b.b.cfg.VPN, b.b.cfg.Photos = v, p
	return b, v, p
}

// press taps a button of the owner's chat.
func (b *bed) press(data string, chat int64) {
	b.b.Handle(context.Background(), tgapi.Update{ID: 2, Callback: &tgapi.Callback{ID: "c", Data: data,
		From: &tgapi.User{ID: chat}, Message: &tgapi.Message{Chat: tgapi.Chat{ID: chat, Type: "private"}}}}, time.Time{}, true)
}

func TestVPNStatus(t *testing.T) {
	b, v, _ := vpnBed(t)
	if got := b.one("/vpn"); !strings.Contains(got, "running, UDP port 51820") || !strings.Contains(got, "Devices: 2, connected: 1") ||
		!strings.Contains(got, "reach only the box") {
		t.Fatal(got)
	}
	v.down = true
	if got := b.one("/vpn"); got != b.b.cfg.Texts.fill("vpn_unavailable") {
		t.Fatal(got)
	}
	b.b.cfg.VPN = nil
	if got := b.one("/vpn"); got != b.b.cfg.Texts.fill("vpn_unavailable") {
		t.Fatal(got)
	}
}

// Add asks first; the tap makes the device and sends the QR once to the same chat, then
// deletes it after qrFor. A token is good once, for its own chat, within confirmFor.
func TestVPNAddFlow(t *testing.T) {
	b, v, p := vpnBed(t)
	for _, bad := range []string{"/vpn add", "/vpn add Phone", "/vpn add -x", "/vpn add " + strings.Repeat("a", 33), "/vpn zap x"} {
		b.clk.Advance(commandRefill)
		if got := b.one(bad); !strings.HasPrefix(got, "Use: /vpn") {
			t.Errorf("%s: %q", bad, got)
		}
	}
	b.clk.Advance(commandRefill)
	vpnAdd(t, b, v, p)
}

// vpnAdd adds "phone" through the tap and revokes it.
func vpnAdd(t *testing.T, b *bed, v *fakeVPN, p *photos) {
	if got := b.one("/vpn add phone"); !strings.Contains(got, "private key") {
		t.Fatal(got)
	}
	tap := b.rec.lastKeys()[0][0].Data
	if len(v.devices) != 0 || !strings.HasPrefix(tap, "/vpn send ") { // nothing made before the tap
		t.Fatalf("made before the tap: %v %q", v.devices, tap)
	}
	b.press(tap, bottest.ChatB) // another chat: nothing at all
	if len(v.devices) != 0 || len(b.rec.take()) != 0 {
		t.Fatal("a stranger's tap was taken")
	}
	b.press(tap, bottest.ChatA)
	if got := fmt.Sprintf("%v %+v", v.devices, p.sent); got != fmt.Sprintf("[phone] [{ChatID:%d Text:%s Buttons:[/vpn del phone] Photo:[%s] Protected:false Deleted:0}]",
		bottest.ChatA, b.b.cfg.Texts.fill("vpn_qr_caption", "{device}", "phone"), "137 80 78 71 32 113 114") {
		t.Fatalf("%v %+v", v.devices, p.sent)
	}
	if string(v.png) != "\x00\x00\x00\x00\x00\x00\x00" {
		t.Fatal("the image was kept")
	}
	if got := b.rec.take(); fmt.Sprint(len(got), strings.Contains(got[0].Text, "server is off")) != "1 true" {
		t.Fatalf("%+v", got)
	}
	b.press(tap, bottest.ChatA) // once only
	if got := b.rec.take(); fmt.Sprint(len(got), len(p.sent), strings.Contains(got[0].Text, "expired")) != "1 1 true" {
		t.Fatalf("%+v", got)
	}
	if err := b.clk.BlockUntilWaiters(1, time.Second); err != nil {
		t.Fatal(err)
	}
	b.clk.Advance(qrFor)
	b.b.Wait()
	if fmt.Sprint(p.deleted) != "[77]" {
		t.Fatalf("deleted %v", p.deleted)
	}
	b.press("/vpn del phone", bottest.ChatA)
	if got := b.rec.take(); fmt.Sprint(len(v.devices), len(got), strings.Contains(got[0].Text, "revoked")) != "0 1 true" {
		t.Fatalf("%v %+v", v.devices, got)
	}
}

// An expired confirmation, refusals and a photo that cannot be sent leave no device.
func TestVPNAddRefused(t *testing.T) {
	b, v, p := vpnBed(t)
	b.clk.Advance(commandRefill)
	b.one("/vpn add tab")
	tap := b.rec.lastKeys()[0][0].Data
	b.clk.Advance(confirmFor + time.Second)
	b.press(tap, bottest.ChatA)
	if got := b.rec.take(); len(v.devices) != 0 || !strings.Contains(got[0].Text, "expired") {
		t.Fatalf("%+v", got)
	}
	p.fail = true
	b.clk.Advance(commandRefill)
	b.one("/vpn add tab")
	b.press(b.rec.lastKeys()[0][0].Data, bottest.ChatA)
	if got := b.rec.take(); len(v.devices) != 0 || !strings.Contains(got[0].Text, "revoked again") {
		t.Fatalf("%v %+v", v.devices, got)
	}
	for code, want := range map[string]string{"exists": "exists already", "not_configured": "public address", "x\nevil": "refused (?)"} {
		v.addCode = code
		b.clk.Advance(commandRefill)
		b.one("/vpn add tab")
		b.press(b.rec.lastKeys()[0][0].Data, bottest.ChatA)
		if got := b.rec.take(); len(got) != 1 || !strings.Contains(got[0].Text, want) {
			t.Errorf("%s: %+v", code, got)
		}
	}
	if strings.Contains(b.log.String(), "phone") || strings.Contains(b.log.String(), "tab") {
		t.Fatal("a device name was logged")
	}
}
