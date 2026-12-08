package routerd

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/sysop"
	"nmb/internal/web/lite"
)

// Package RTUI2: the daemon's side of the firmware update and the factory reset, against a fake
// helper. The helper's own checks are tested in tools/router/rcfg-fw-cases.sh (busybox).

const sysRootConf = "[web]\nenabled = true\nactions = all\n"

type fakeSysHelper struct {
	mu    sync.Mutex
	state sysop.Answer
	asks  []string
	got   []byte
	fail  bool
}

func (f *fakeSysHelper) Ask(verb string, fields ...sysop.Field) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return "", errors.New("down")
	}
	f.asks = append(f.asks, verb)
	f.state.ID = "id" + string(rune('a'+len(f.asks)))
	return f.state.ID, nil
}

func (f *fakeSysHelper) Read() (sysop.Answer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state, nil
}

func (f *fakeSysHelper) Upload(body io.Reader, size int64, tick func()) error {
	b, err := io.ReadAll(io.LimitReader(body, size))
	tick()
	f.mu.Lock()
	f.got = b
	f.mu.Unlock()
	if int64(len(b)) != size {
		return sysop.ErrShortBody
	}
	return err
}

func (f *fakeSysHelper) set(state string, size int64) {
	f.mu.Lock()
	f.state.State, f.state.Size = state, size
	f.mu.Unlock()
}

func sysBed(t *testing.T, conf string) (*actBed, *fakeSysHelper) {
	b := newActBed(t, conf)
	h := &fakeSysHelper{state: sysop.Answer{State: "idle"}}
	b.a.sys = newSysPart(h)
	return b, h
}

func sig() string {
	return base64.StdEncoding.EncodeToString(append([]byte("Ed"), make([]byte, 72)...))
}

func (b *actBed) sys(kind int, session uint64, pw string, pairs ...string) lite.ActionAnswer {
	var fields []lite.Field
	for i := 0; i+1 < len(pairs); i += 2 {
		fields = append(fields, lite.Field{Name: pairs[i], Value: pairs[i+1]})
	}
	r := lite.ActionRequest{Kind: kind, Session: session, Fields: fields}
	if kind != lite.ActionFwCancel && kind != lite.ActionSystem {
		r.Confirm = b.confirm(pw)
	}
	b.clk.Advance(sysGap)
	return b.a.Do(r)
}

// TestSystemNeedsActionsAll: with [web] actions = test (or off) no system action and no upload
// reaches the helper, also not with the right password.
func TestSystemNeedsActionsAll(t *testing.T) {
	for _, conf := range []string{"[web]\nenabled = true\nactions = test\n", "[web]\nenabled = true\nactions = off\n"} {
		b, h := sysBed(t, conf)
		for _, k := range []int{lite.ActionSystem, lite.ActionFwPrepare, lite.ActionFwFlash, lite.ActionFwCancel, lite.ActionFactory} {
			if ans := b.sys(k, 1, actPassword, "size", "10", "sig", sig(), "word", FactoryWord); ans.Code != lite.ActActionsOff {
				t.Errorf("%q kind %d: %+v", conf, k, ans)
			}
		}
		if ans := b.a.Upload(lite.UploadRequest{Session: 1, Size: 3, Body: strings.NewReader("abc"), Tick: func() {}}); ans.Code != lite.ActActionsOff {
			t.Errorf("upload: %+v", ans)
		}
		if len(h.asks) != 0 || b.hashes.Load() != 0 {
			t.Fatalf("asks %v, %d password checks", h.asks, b.hashes.Load())
		}
	}
}

// TestFirmwareForm: a bad form costs no password check; a wrong password and a flash before
// verified reach no helper.
func TestFirmwareForm(t *testing.T) {
	b, h := sysBed(t, sysRootConf)
	for name, ans := range map[string]lite.ActionAnswer{
		"bad size":      b.sys(lite.ActionFwPrepare, 1, actPassword, "size", "0", "sig", sig()),
		"too large":     b.sys(lite.ActionFwPrepare, 1, actPassword, "size", "8126465", "sig", sig()),
		"bad signature": b.sys(lite.ActionFwPrepare, 1, actPassword, "size", "10", "sig", "AAAA"),
		"no signature":  b.sys(lite.ActionFwPrepare, 1, actPassword, "size", "10"),
	} {
		if ans.Code != lite.ActInvalid {
			t.Errorf("%s: %+v", name, ans)
		}
	}
	if b.hashes.Load() != 0 {
		t.Fatal("a bad form cost a password check")
	}
	if ans := b.sys(lite.ActionFwPrepare, 1, "wrong", "size", "10", "sig", sig()); ans.Login == nil || len(h.asks) != 0 {
		t.Fatalf("wrong password: %+v asks %v", ans, h.asks)
	}
	if ans := b.sys(lite.ActionFwFlash, 1, actPassword); ans.Code != lite.ActWrongState {
		t.Fatalf("flash before verified: %+v", ans)
	}
}

// TestFirmwareFlow: prepare, upload by the same session at the prepared size while the helper
// is ready, flash only when verified; each step one audit line.
func TestFirmwareFlow(t *testing.T) {
	b, h := sysBed(t, sysRootConf)
	if ans := b.sys(lite.ActionFwPrepare, 1, actPassword, "size", "10", "sig", sig()); ans.Code != "" || ans.Accepted != lite.ActAccepted {
		t.Fatalf("prepare: %+v", ans)
	}
	h.set("ready", 10)
	up := func(session uint64, body string) lite.ActionAnswer {
		return b.a.Upload(lite.UploadRequest{Session: session, Size: int64(len(body)), Body: strings.NewReader(body), Tick: func() {}})
	}
	if ans := up(2, "0123456789"); ans.Code != lite.ActWrongState {
		t.Fatalf("another session's upload: %+v", ans)
	}
	if ans := up(1, "012345678"); ans.Code != lite.ActWrongState {
		t.Fatalf("another size: %+v", ans)
	}
	if ans := up(1, "0123456789"); ans.Code != "" || !bytes.Equal(h.got, []byte("0123456789")) {
		t.Fatalf("upload: %+v got %q", ans, h.got)
	}
	if ans := up(1, "0123456789"); ans.Code != lite.ActWrongState {
		t.Fatalf("a second upload of the same prepare: %+v", ans)
	}
	h.set("verified", 10)
	if ans := b.sys(lite.ActionSystem, 1, ""); ans.Code != "" || !ans.Body.(systemBody).Mine {
		t.Fatalf("state: %+v", ans)
	}
	if ans := b.sys(lite.ActionFwFlash, 1, actPassword); ans.Code != "" {
		t.Fatalf("flash: %+v", ans)
	}
	if got := strings.Join(h.asks, ","); got != "fw_prepare,fw_flash" {
		t.Fatalf("asks %s", got)
	}
	b.clk.Advance(time.Second)
	lines, _, _ := b.a.tick()
	var events []string
	for _, l := range lines {
		events = append(events, l.event)
	}
	if got := strings.Join(events, ","); got != "web_system_fw_prepare,web_system_upload,web_system_fw_flash" {
		t.Fatalf("audit %s", got)
	}
}

// TestFactoryReset: the typed word exactly, the password, the helper idle; nothing else asks.
func TestFactoryReset(t *testing.T) {
	b, h := sysBed(t, sysRootConf)
	for _, w := range []string{"", "reset", "RESET ", "YES"} {
		if ans := b.sys(lite.ActionFactory, 1, actPassword, "word", w); ans.Code != lite.ActInvalid || ans.Field != "word" {
			t.Errorf("word %q: %+v", w, ans)
		}
	}
	h.set("ready", 10)
	if ans := b.sys(lite.ActionFactory, 1, actPassword, "word", FactoryWord); ans.Code != lite.ActWrongState {
		t.Fatalf("reset during an update: %+v", ans)
	}
	h.set("idle", 0)
	if ans := b.sys(lite.ActionFactory, 1, "wrong", "word", FactoryWord); ans.Login == nil {
		t.Fatalf("wrong password: %+v", ans)
	}
	if ans := b.sys(lite.ActionFactory, 1, actPassword, "word", FactoryWord); ans.Code != "" || strings.Join(h.asks, ",") != "factory" {
		t.Fatalf("reset: %+v %v", ans, h.asks)
	}
}

// TestSystemWithoutHelper: the general build (no helper) answers unavailable.
func TestSystemWithoutHelper(t *testing.T) {
	b := newActBed(t, sysRootConf)
	if ans := b.sys(lite.ActionSystem, 1, ""); ans.Code != lite.ActUnavailable {
		t.Fatalf("%+v", ans)
	}
	if ans := b.a.Upload(lite.UploadRequest{Session: 1, Size: 1, Body: strings.NewReader("a"), Tick: func() {}}); ans.Code != lite.ActUnavailable {
		t.Fatalf("%+v", ans)
	}
}
