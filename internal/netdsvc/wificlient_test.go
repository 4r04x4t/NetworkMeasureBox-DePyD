//go:build !router

package netdsvc

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net"
	nmbclock "nmb/internal/clock"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nmb/internal/netd/wifi"
	"nmb/internal/testbed/clock"
)

// miniWPA answers a station's control socket like wpa_supplicant: it is COMPLETED on the
// network last selected and records the SSIDs set.
type miniWPA struct {
	mu    sync.Mutex
	ssids []string
	cmds  []string
	done  chan struct{}
	once  sync.Once
}

func (f *miniWPA) Wait() error { <-f.done; return nil }
func (f *miniWPA) Kill() error { f.once.Do(func() { close(f.done) }); return nil }

func (f *miniWPA) serve(t *testing.T, path string) {
	c, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		defer f.Kill()
		buf := make([]byte, 4096)
		for {
			n, from, err := c.ReadFromUnix(buf)
			if err != nil {
				return
			}
			cmd := string(buf[:n])
			_, _ = c.WriteToUnix([]byte(f.answer(cmd)), from)
			if cmd == "TERMINATE" {
				_ = c.Close()
				return
			}
		}
	}()
}

func (f *miniWPA) answer(cmd string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cmds = append(f.cmds, cmd)
	switch {
	case cmd == "PING":
		return "PONG\n"
	case cmd == "ADD_NETWORK":
		return "0\n"
	case cmd == "STATUS":
		if len(f.ssids) == 0 {
			return "wpa_state=DISCONNECTED\n"
		}
		return "wpa_state=COMPLETED\nmode=station\nfreq=2412\nssid=" + f.ssids[len(f.ssids)-1] + "\n"
	case strings.HasPrefix(cmd, "SET_NETWORK 0 ssid "):
		b, _ := hex.DecodeString(strings.TrimPrefix(cmd, "SET_NETWORK 0 ssid "))
		f.ssids = append(f.ssids, string(b))
	}
	return "OK\n"
}

func (f *miniWPA) last() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ssids[len(f.ssids)-1]
}

type clientBed struct {
	sc   *stationCtl
	wpa  *miniWPA
	clk  *clock.FakeClock
	file string
	logs []string
}

// newClientBed runs a station on the settings' network "home" with a fake wpa_supplicant.
func newClientBed(t *testing.T, ap bool) *clientBed {
	t.Helper()
	dir, err := os.MkdirTemp("", "wc") // #nosec G703 -- a test folder (socket names are short)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	b := &clientBed{wpa: &miniWPA{done: make(chan struct{})}, clk: clock.New(time.Unix(1700000000, 0), time.UTC),
		file: filepath.Join(t.TempDir(), "saved.json")}
	start := func(_ context.Context, _, iface, _ string) (wifi.Proc, error) {
		b.wpa.serve(t, filepath.Join(dir, "ctrl", iface))
		return b.wpa, nil
	}
	st := wifi.New(wifi.Paths{Dir: dir, Root: t.TempDir()}, nmbclock.New(nil, nil), start, func(string) (int, error) { return 7, nil })
	p := wifi.Plan{Manage: "wlan9", Enabled: true, SSID: "home", Pass: "home pass 1"}
	if ap {
		p = wifi.Plan{Manage: "wlan9", AP: &wifi.AP{SSID: "box", PSK: "box pass 12", Security: "wpa2", FreqMHz: 2437}}
	}
	b.sc = &stationCtl{st: st, plan: func() (wifi.Plan, error) { return p, nil }, router: func() bool { return ap },
		saved: &savedStore{file: b.file}, clk: b.clk, logf: func(s string) { b.logs = append(b.logs, s) }}
	b.sc.sync(context.Background())
	t.Cleanup(st.Stop)
	return b
}

func (b *clientBed) call(r WifiRequest) WifiReply { return b.sc.call(context.Background(), r) }

// A join off a connected network waits for its confirm; unconfirmed, the station goes back
// after 300 s (the owner may reach the box over the network it left).
func TestJoinRevertsWithoutConfirm(t *testing.T) {
	b := newClientBed(t, false)
	if b.call(WifiRequest{Op: OpWifiScan}).Station.State != wifi.StateConnected {
		t.Fatal("the bed is not connected to home")
	}
	r := b.call(WifiRequest{Op: OpWifiJoin, SSID: "cafe", Pass: "cafe pass 1"})
	if r.Error != "" || r.ConfirmBy != 1700000300 || b.wpa.last() != "cafe" {
		t.Fatalf("join %+v last=%s", r, b.wpa.last())
	}
	if r := b.call(WifiRequest{Op: OpWifiJoin, SSID: "other", Pass: "other pass"}); r.Error != ErrCodePending {
		t.Fatalf("a second join while one waits: %+v", r)
	}
	b.clk.Advance(299 * time.Second)
	b.sc.revertDue(context.Background())
	if b.wpa.last() != "cafe" {
		t.Fatal("reverted before the deadline")
	}
	b.clk.Advance(2 * time.Second)
	b.sc.revertDue(context.Background())
	if b.wpa.last() != "home" || len(b.logs) != 1 || b.logs[0] != "wifi_join_reverted" {
		t.Fatalf("not reverted: last=%s logs=%v", b.wpa.last(), b.logs)
	}
	if r := b.call(WifiRequest{Op: OpWifiConfirm}); r.Error != ErrCodeNoPending {
		t.Fatalf("confirm after the revert: %+v", r)
	}
}

func TestJoinConfirmed(t *testing.T) {
	b := newClientBed(t, false)
	b.call(WifiRequest{Op: OpWifiScan})
	b.call(WifiRequest{Op: OpWifiJoin, SSID: "cafe", Pass: "cafe pass 1"})
	if r := b.call(WifiRequest{Op: OpWifiConfirm}); r.Error != "" || r.ConfirmBy != 0 {
		t.Fatalf("confirm %+v", r)
	}
	b.clk.Advance(time.Hour)
	b.sc.revertDue(context.Background())
	if b.wpa.last() != "cafe" {
		t.Fatal("a confirmed join was undone")
	}
}

func TestJoinRefusals(t *testing.T) {
	b := newClientBed(t, false)
	before := len(b.wpa.ssids)
	for req, code := range map[WifiRequest]string{
		{Op: OpWifiJoin, SSID: "cafe"}:                                    ErrCodeOpenTick,
		{Op: OpWifiJoin, SSID: "cafe", Pass: "cafe pass 1", Open: true}:   ErrCodeBadNetwork,
		{Op: OpWifiJoin, SSID: "", Pass: "cafe pass 1"}:                   ErrCodeBadNetwork,
		{Op: OpWifiJoin, SSID: strings.Repeat("x", 33), Pass: "12345678"}: ErrCodeBadNetwork,
		{Op: OpWifiJoin, SSID: "a\nb", Pass: "12345678"}:                  ErrCodeBadNetwork,
		{Op: OpWifiJoin, SSID: "cafe", Pass: "1234567"}:                   ErrCodeBadNetwork,
		{Op: OpWifiJoin, SSID: "cafe", Pass: "12345678\n"}:                ErrCodeBadNetwork,
		{Op: OpWifiActivate, SSID: "never saved"}:                         ErrCodeNotSaved,
		{Op: OpWifiDelete, SSID: "never saved"}:                           ErrCodeNotSaved,
		{Op: OpWifiConfirm}:                                               ErrCodeNoPending,
	} {
		if r := b.call(req); r.Error != code {
			t.Errorf("%+v: %q, want %q", req.Op, r.Error, code)
		}
	}
	if len(b.wpa.ssids) != before {
		t.Fatalf("a refused join reached wpa_supplicant: %v", b.wpa.ssids)
	}
	if r := b.call(WifiRequest{Op: OpWifiJoin, SSID: "free", Open: true}); r.Error != "" || b.wpa.last() != "free" {
		t.Fatalf("an open network with the tick: %+v", r)
	}
}

// The access point the owner may be using is never replaced by a join.
func TestJoinKeepsAccessPoint(t *testing.T) {
	b := newClientBed(t, true)
	before := len(b.wpa.ssids) // the access point's own block
	if r := b.call(WifiRequest{Op: OpWifiJoin, SSID: "cafe", Pass: "cafe pass 1"}); r.Error != ErrCodeAPMode {
		t.Fatalf("join in AP mode: %+v", r)
	}
	if len(b.wpa.ssids) != before || b.wpa.last() != "box" {
		t.Fatalf("the access point's block was replaced: %v", b.wpa.ssids)
	}
}

// Saved networks keep their passphrase root-only; no answer carries it.
func TestSavedNetworks(t *testing.T) {
	b := newClientBed(t, false)
	if r := b.call(WifiRequest{Op: OpWifiJoin, SSID: "cafe", Pass: "cafe pass 1", Save: true}); r.Error != "" {
		t.Fatalf("join+save %+v", r)
	}
	b.call(WifiRequest{Op: OpWifiConfirm})
	fi, err := os.Stat(b.file)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("saved file %v %v", fi, err)
	}
	r := b.call(WifiRequest{Op: OpWifiSaved})
	out, _ := json.Marshal(r)
	if len(r.Saved) != 1 || r.Saved[0].SSID != "cafe" || r.Saved[0].Open || strings.Contains(string(out), "cafe pass") {
		t.Fatalf("saved %s", out)
	}
	b.call(WifiRequest{Op: OpWifiJoin, SSID: "home", Pass: "home pass 1"})
	b.call(WifiRequest{Op: OpWifiConfirm})
	if r := b.call(WifiRequest{Op: OpWifiActivate, SSID: "cafe"}); r.Error != "" || b.wpa.last() != "cafe" {
		t.Fatalf("activate %+v", r)
	}
	b.call(WifiRequest{Op: OpWifiConfirm})
	if r := b.call(WifiRequest{Op: OpWifiDelete, SSID: "cafe"}); r.Error != "" || len(b.call(WifiRequest{Op: OpWifiSaved}).Saved) != 0 {
		t.Fatalf("delete %+v", r)
	}
	for i := range maxSaved {
		b.sc.saved.put(wifi.Network{SSID: strings.Repeat("n", i+1)})
	}
	if code := b.sc.saved.put(wifi.Network{SSID: "one more"}); code != ErrCodeSavedFull {
		t.Fatalf("17th: %q", code)
	}
}

// The verb line is checked: unknown fields and ops are refused.
func TestWifiOpVerbClient(t *testing.T) {
	b := newClientBed(t, false)
	s := &Server{Station: b.sc.call, Clock: b.clk}
	if got := string(s.wifiOpVerb([]byte(`{"op":"wifi.join","ssid":"a","psk":"x"}`))); got != `{"refused":"bad_request"}` {
		t.Fatalf("unknown field: %s", got)
	}
	if got := string(s.wifiOpVerb([]byte(`{"op":"wifi.saved"}`))); strings.Contains(got, "refused") {
		t.Fatalf("saved: %s", got)
	}
}

// LEFTOVERS-1 item 5: a waiting join survives a restart of nmb-netd: the new station waits for
// the time left and then goes back; the state file is root's alone and goes with the revert.
func TestJoinPendingSurvivesRestart(t *testing.T) {
	b := newClientBed(t, false)
	b.sc.pendFile = filepath.Join(t.TempDir(), "wifi-pending.json")
	b.call(WifiRequest{Op: OpWifiScan})
	if r := b.call(WifiRequest{Op: OpWifiJoin, SSID: "cafe", Pass: "cafe pass 1"}); r.Error != "" {
		t.Fatalf("join %+v", r)
	}
	if fi, err := os.Stat(b.sc.pendFile); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("state file: %v", err)
	}
	b.clk.Advance(100 * time.Second)
	again := &stationCtl{st: b.sc.st, plan: b.sc.plan, saved: b.sc.saved, clk: b.clk, pendFile: b.sc.pendFile,
		logf: func(s string) { b.logs = append(b.logs, s) }}
	again.restorePending()
	if again.pendingBy() != 1700000300 {
		t.Fatalf("after the restart: by %d", again.pendingBy())
	}
	b.clk.Advance(199 * time.Second)
	again.revertDue(context.Background())
	if b.wpa.last() != "cafe" {
		t.Fatal("reverted before the deadline")
	}
	b.clk.Advance(2 * time.Second)
	again.revertDue(context.Background())
	if b.wpa.last() != "home" {
		t.Fatalf("not reverted after the restart: %s", b.wpa.last())
	}
	if _, err := os.Stat(b.sc.pendFile); !os.IsNotExist(err) {
		t.Fatal("state file kept after the revert")
	}
}

// A kept join that does not parse, names no valid network or lies about its time is not taken
// as it is: the file is removed, or the wait is at most 300 s.
func TestJoinPendingRefusals(t *testing.T) {
	clk := clock.New(time.Unix(1700000000, 0), time.UTC)
	for name, body := range map[string]string{"garbage": "{", "no network": `{"prev":{"ssid":""},"by":1700000100}`, "no time": `{"prev":{"ssid":"home","pass":"home pass 1"}}`} {
		f := filepath.Join(t.TempDir(), "p.json")
		if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		c := &stationCtl{clk: clk, pendFile: f}
		c.restorePending()
		if _, err := os.Stat(f); c.pending != nil || !os.IsNotExist(err) {
			t.Errorf("%s: taken or kept", name)
		}
	}
	f := filepath.Join(t.TempDir(), "p.json")
	if err := os.WriteFile(f, []byte(`{"prev":{"ssid":"home","pass":"home pass 1"},"by":1800000000}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &stationCtl{clk: clk, pendFile: f}
	c.restorePending()
	if c.pendingBy() != 1700000300 {
		t.Fatalf("a far time not cut: %d", c.pendingBy())
	}
}
