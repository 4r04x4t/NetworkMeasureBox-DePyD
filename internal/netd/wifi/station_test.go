//go:build !router

package wifi

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// fakeWPA is a control socket that answers like wpa_supplicant 2.11 and records the commands.
type fakeWPA struct {
	mu     sync.Mutex
	cmds   []string
	state  string
	fail   string // a verb answered FAIL
	conn   *net.UnixConn
	done   chan struct{}
	killed bool
}

func (f *fakeWPA) serve(t *testing.T, path string) {
	t.Helper()
	c, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	f.conn = c
	go func() {
		buf := make([]byte, 4096)
		for {
			n, from, err := c.ReadFromUnix(buf)
			if err != nil {
				return
			}
			cmd := string(buf[:n])
			a := f.answer(cmd)
			_, _ = c.WriteToUnix([]byte("<3>CTRL-EVENT-SCAN-STARTED "), from) // an event first: skipped
			_, _ = c.WriteToUnix([]byte(a), from)
			if cmd == "TERMINATE" {
				_ = c.Close()
				close(f.done)
				return
			}
		}
	}()
}

func (f *fakeWPA) answer(cmd string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cmds = append(f.cmds, cmd)
	verb := strings.Fields(cmd)[0]
	switch {
	case f.fail != "" && verb == f.fail:
		return "FAIL\n"
	case verb == "PING":
		return "PONG\n"
	case verb == "ADD_NETWORK":
		return "0\n"
	case verb == "STATUS":
		if f.state == "COMPLETED" {
			return "bssid=02:00:00:00:01:00\nfreq=2412\nssid=home net\nid=0\nmode=station\nkey_mgmt=SAE\nwpa_state=COMPLETED\n"
		}
		return "wpa_state=" + f.state + "\n"
	}
	return "OK\n"
}

func (f *fakeWPA) Wait() error { <-f.done; return nil }
func (f *fakeWPA) Kill() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.killed {
		f.killed = true
		_ = f.conn.Close()
		close(f.done)
	}
	return nil
}

func (f *fakeWPA) commands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.cmds...)
}

type bed struct {
	st    *Station
	fake  *fakeWPA
	dir   string
	conf  string
	start int
}

func newBed(t *testing.T) *bed {
	t.Helper()
	b := &bed{dir: shortDir(t), fake: &fakeWPA{state: "DISCONNECTED", done: make(chan struct{})}}
	root := t.TempDir()
	starter := func(_ context.Context, bin, iface, conf string) (Proc, error) {
		b.start++
		raw, err := os.ReadFile(conf) // #nosec G304 -- the station's own file in the test folder
		if err != nil {
			return nil, err
		}
		b.conf = string(raw)
		b.fake.serve(t, filepath.Join(b.dir, "ctrl", iface))
		return b.fake, nil
	}
	b.st = New(Paths{Dir: b.dir, Root: root, Binary: "/x/wpa_supplicant"}, starter, func(string) (int, error) { return 7, nil })
	t.Cleanup(b.st.Stop)
	return b
}

// shortDir is a folder short enough for a Unix socket name (108 bytes).
func shortDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "nw") // #nosec G703 -- a test folder
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}

func plan(pass string) Plan {
	return Plan{Manage: "wlan9", Enabled: true, SSID: "home net", Pass: Secret(pass), Country: "HU"}
}

func TestApplyConnectsWPA2WPA3(t *testing.T) {
	b := newBed(t)
	ctx := context.Background()
	b.st.Apply(ctx, plan("correct horse 1"), nil)
	if st := b.st.Status(); st.State != StateConnecting {
		t.Fatalf("state %+v", st)
	}
	if !strings.Contains(b.conf, "country=HU\n") || strings.Contains(b.conf, "correct horse") {
		t.Fatalf("conf %q", b.conf)
	}
	want := []string{"PING", "REMOVE_NETWORK all", "ADD_NETWORK", "SET_NETWORK 0 ssid 686f6d65206e6574",
		"SET_NETWORK 0 key_mgmt WPA-PSK WPA-PSK-SHA256 SAE", `SET_NETWORK 0 psk "correct horse 1"`,
		`SET_NETWORK 0 sae_password "correct horse 1"`, "SET_NETWORK 0 ieee80211w 1", "SELECT_NETWORK 0"}
	if got := b.fake.commands(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("commands\n%q\nwant\n%q", got, want)
	}
	b.fake.mu.Lock()
	b.fake.state = "COMPLETED"
	b.fake.mu.Unlock()
	st := b.st.Refresh(ctx)
	if st.State != StateConnected || st.SSID != "home net" || st.FreqMHz != 2412 || st.KeyMgmt != "SAE" {
		t.Fatalf("refresh %+v", st)
	}
	if err := b.st.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.st.Disconnect(ctx); err != nil || b.st.Status().State != StateIdle {
		t.Fatalf("disconnect %v %+v", err, b.st.Status())
	}
	b.st.Apply(ctx, Plan{}, nil)
	if st := b.st.Status(); st.State != StateOff {
		t.Fatalf("off %+v", st)
	}
	if got := b.fake.commands(); got[len(got)-1] != "TERMINATE" {
		t.Fatalf("not terminated: %q", got)
	}
}

func TestOpenAndHexAndHidden(t *testing.T) {
	for _, c := range []struct {
		pass   string
		hidden bool
		want   []string
	}{
		{"", false, []string{"SET_NETWORK 0 key_mgmt NONE"}},
		{strings.Repeat("ab", 32), true, []string{"SET_NETWORK 0 key_mgmt WPA-PSK WPA-PSK-SHA256",
			"SET_NETWORK 0 psk " + strings.Repeat("ab", 32), "SET_NETWORK 0 ieee80211w 1", "SET_NETWORK 0 scan_ssid 1"}},
	} {
		b := newBed(t)
		p := plan(c.pass)
		p.Hidden = c.hidden
		b.st.Apply(context.Background(), p, nil)
		got := strings.Join(b.fake.commands(), "|")
		if !strings.Contains(got, strings.Join(c.want, "|")+"|SELECT_NETWORK 0") {
			t.Errorf("%q: %s", c.pass, got)
		}
	}
}

// A failed command leaves the station failed, and no error names the passphrase.
func TestCommandFailureHidesSecret(t *testing.T) {
	b := newBed(t)
	b.fake.fail = "SET_NETWORK"
	b.st.Apply(context.Background(), plan("secret pass 99"), nil)
	if st := b.st.Status(); st.State != StateFailed || st.Reason != "command_failed" {
		t.Fatalf("%+v", st)
	}
	err := b.st.Connect(context.Background())
	if err == nil || strings.Contains(err.Error(), "secret pass") || !errors.Is(err, ErrCtrl) {
		t.Fatalf("error %v", err)
	}
}

// An interface another manager holds is refused before anything starts.
func TestForeignRefused(t *testing.T) {
	b := newBed(t)
	root := t.TempDir()
	b.st.paths.Root = root
	if err := os.MkdirAll(filepath.Join(root, "run/netplan"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "run/netplan/wpa-wlan9.conf"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	b.st.Apply(context.Background(), plan("correct horse 1"), nil)
	if st := b.st.Status(); st.State != StateRefused || st.Reason != "managed_by_netplan" || b.start != 0 {
		t.Fatalf("%+v starts=%d", st, b.start)
	}
	if err := b.st.Connect(context.Background()); !errors.Is(err, ErrNotRunning) {
		t.Fatal(err)
	}
}

func TestForeignMarks(t *testing.T) {
	cases := map[string]map[string]string{
		"":               {"etc/netplan/01.yaml": "network:\n  ethernets:\n    eth0: {}\n"},
		"wpa_supplicant": {"run/wpa_supplicant/wlan9": ""},
		"netplan":        {"etc/netplan/50.yaml": "network:\n  wifis:\n    wlan9:\n      access-points: {}\n"},
		"NetworkManager": {"run/NetworkManager/devices/7": "[device]\nmanaged=true\n"},
	}
	for want, files := range cases {
		root := t.TempDir()
		for p, text := range files {
			_ = os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o750)
			if err := os.WriteFile(filepath.Join(root, p), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got := Foreign(os.DirFS(root), "wlan9", 7); got != want {
			t.Errorf("%v: got %q want %q", files, got, want)
		}
	}
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "run/NetworkManager/devices"), 0o750)
	_ = os.WriteFile(filepath.Join(root, "run/NetworkManager/devices/7"), []byte("managed=false\n"), 0o600)
	if got := Foreign(os.DirFS(root), "wlan9", 7); got != "" {
		t.Errorf("unmanaged by NetworkManager: %q", got)
	}
}

func TestPlanLoad(t *testing.T) {
	p, err := Load(map[string]string{"manage": "wlan0"}, map[string]string{"enabled": "true", "ssid": "home", "password": "12345678"},
		map[string]string{"wifi_country_code": "hu"})
	if err != nil || p.Manage != "wlan0" || !p.Enabled || p.Country != "HU" || p.Pass.String() != "set" {
		t.Fatalf("%#v %v", p, err)
	}
	if s := (Secret("x")).GoString(); s != "set" {
		t.Fatal(s)
	}
	d, err := Load(nil, nil, nil)
	if err != nil || d.Manage != "" || d.Country != "" || d.Enabled {
		t.Fatalf("defaults %#v %v", d, err)
	}
	for _, bad := range []map[string]string{{"password": "short"}, {"password": strings.Repeat("x", 64)}} {
		if _, err := Load(nil, bad, nil); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	if _, err := Load(map[string]string{"manage": "wl an"}, nil, nil); err == nil {
		t.Error("bad interface accepted")
	}
}
