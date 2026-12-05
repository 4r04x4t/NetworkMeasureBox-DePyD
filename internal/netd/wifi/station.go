//go:build !router

package wifi

import (
	"context"
	"errors"
	"fmt"
	"nmb/internal/clock"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The station's states (Status.State).
const (
	StateOff        = "off"          // no interface to manage, or the station is switched off
	StateRefused    = "refused"      // the interface is another manager's (Status.Reason names it)
	StateStarting   = "starting"     // wpa_supplicant is starting
	StateIdle       = "idle"         // running, not told to join a network
	StateConnecting = "connecting"   // joining (wpa_supplicant's states up to 4WAY/GROUP_HANDSHAKE)
	StateConnected  = "connected"    // COMPLETED
	StateFailed     = "failed"       // wpa_supplicant did not start or did not answer
	StateNoPlan     = "plan_invalid" // the settings do not pass their checks
	StateAP         = "access_point" // serving the access point (router mode, ap.go)
)

// Status is the station's state for netd's answers; no passphrase, no hardware address.
type Status struct {
	Iface   string `json:"iface,omitempty"`
	State   string `json:"state"`
	Reason  string `json:"reason,omitempty"`
	SSID    string `json:"ssid,omitempty"` // the network joined (the owner's own setting)
	FreqMHz int    `json:"freq_mhz,omitempty"`
	WPA     string `json:"wpa_state,omitempty"` // wpa_supplicant's own word
	KeyMgmt string `json:"key_mgmt,omitempty"`  // WPA2-PSK, SAE, NONE
	Country string `json:"country,omitempty"`
}

// Paths are where the station keeps its files: Dir is netd's runtime folder for wpa_supplicant
// (its control socket folder and the generated file, mode 0700), Root the file system the
// foreign marks are looked up in ("/" outside tests), Binary the program.
type Paths struct {
	Dir    string
	Root   string
	Binary string
}

// Starter starts wpa_supplicant for the interface with the file conf (a fake in tests).
type Starter func(ctx context.Context, binary, iface, conf string) (Proc, error)

// Proc is the running program.
type Proc interface {
	Wait() error
	Kill() error
}

// Station is the one managed interface's wpa_supplicant and its client.
type Station struct {
	paths   Paths
	clk     clock.Clock
	start   Starter
	index   func(string) (int, error)
	mu      sync.Mutex
	plan    Plan
	proc    Proc
	ctrl    *Ctrl
	st      Status
	exited  chan struct{}
	netID   string
	cur     Network // the network last joined (Join or the plan's)
	running bool
	last    atomic.Value // Status, for a Refresh while the station is busy
}

// New makes the station; nothing starts until Apply.
func New(p Paths, clk clock.Clock, start Starter, index func(string) (int, error)) *Station {
	if start == nil {
		start = ExecStarter
	}
	s := &Station{paths: p, clk: clk, start: start, index: index, st: Status{State: StateOff}}
	s.last.Store(s.st)
	return s
}

// Status is the current state.
func (s *Station) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st
}

// Apply brings the station to the plan: stops it when nothing is managed or the interface
// changed, starts wpa_supplicant on a free interface and, when the plan is enabled and names a
// network, joins it. A plan error leaves a running station as it is and says so.
func (s *Station) Apply(ctx context.Context, p Plan, perr error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if perr != nil {
		s.st.Reason = StateNoPlan
		if !s.running {
			s.st = Status{State: StateNoPlan}
		}
		return
	}
	if s.running && (p.Manage != s.plan.Manage || p.Country != s.plan.Country || (p.AP == nil) != (s.plan.AP == nil)) {
		s.stopLocked() // another interface, domain or role: a fresh wpa_supplicant
	}
	apChanged := p.AP.sum() != s.plan.AP.sum()
	s.plan = p
	if p.Manage == "" {
		s.stopLocked()
		s.st = Status{State: StateOff}
		return
	}
	fresh := !s.running
	if !s.running {
		if err := s.startLocked(ctx); err != nil {
			return
		}
	}
	switch {
	case p.AP != nil:
		if fresh || apChanged {
			_ = s.apLocked(ctx)
		}
	case p.Enabled && p.SSID != "":
		_ = s.connectLocked(ctx, p.network())
	}
}

// apLocked replaces netd's one network block with the access point and selects it.
func (s *Station) apLocked(ctx context.Context) error {
	c := s.ctrl
	if _, err := c.Request(ctx, "REMOVE_NETWORK all"); err != nil {
		return s.cmdFail(err)
	}
	id, err := c.Request(ctx, "ADD_NETWORK")
	id = strings.TrimSpace(id)
	if err != nil || !numeric(id) {
		return s.cmdFail(fmt.Errorf("%w: ADD_NETWORK", ErrCtrl))
	}
	for _, cmd := range s.plan.AP.apCommands(id) {
		if err := c.ok(ctx, cmd); err != nil {
			return s.cmdFail(err)
		}
	}
	s.netID = id
	s.st.State = StateStarting
	return nil
}

// startLocked checks the interface is free and starts wpa_supplicant on it.
func (s *Station) startLocked(ctx context.Context) error {
	p := s.plan
	idx, err := s.index(p.Manage)
	if err != nil {
		s.st = Status{Iface: p.Manage, State: StateFailed, Reason: "no_such_interface"}
		return err
	}
	if who := Foreign(os.DirFS(s.paths.Root), p.Manage, idx); who != "" {
		s.st = Status{Iface: p.Manage, State: StateRefused, Reason: "managed_by_" + strings.ToLower(who)}
		return errors.New("wifi: interface held by " + who)
	}
	s.st = Status{Iface: p.Manage, State: StateStarting, Country: p.Country}
	ctrlDir := filepath.Join(s.paths.Dir, "ctrl")
	if err := os.MkdirAll(ctrlDir, 0o700); err != nil {
		return s.failLocked("runtime_folder", err)
	}
	conf := filepath.Join(s.paths.Dir, "wpa.conf")
	if err := os.WriteFile(conf, []byte(confText(ctrlDir, p.Country, p.AP != nil)), 0o600); err != nil {
		return s.failLocked("runtime_folder", err)
	}
	proc, err := s.start(ctx, s.paths.Binary, p.Manage, conf)
	if err != nil {
		return s.failLocked("not_started", err)
	}
	s.proc, s.exited, s.running = proc, make(chan struct{}), true
	go func(done chan struct{}) { _ = proc.Wait(); close(done) }(s.exited)
	c, err := s.dialLocked(ctx, filepath.Join(ctrlDir, p.Manage))
	if err != nil {
		s.stopLocked()
		return s.failLocked("no_control_socket", err)
	}
	s.ctrl = c
	s.st.State = StateIdle
	return nil
}

// confText is the generated file: the control socket folder, no network, no secret. An access
// point takes SAE's hash-to-element and hunting-and-pecking both (sae_pwe=2), so WPA3 clients of
// either kind join.
func confText(ctrlDir, country string, ap bool) string {
	var b strings.Builder
	b.WriteString("ctrl_interface=" + ctrlDir + "\nupdate_config=0\nap_scan=1\n")
	if ap {
		b.WriteString("sae_pwe=2\n")
	}
	if country != "" {
		b.WriteString("country=" + country + "\n")
	}
	return b.String()
}

// dialLocked waits for the control socket (wpa_supplicant makes it after its start).
func (s *Station) dialLocked(ctx context.Context, path string) (*Ctrl, error) {
	ctx, cancel := s.clk.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	t := s.clk.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		c, err := Dial(path, s.paths.Dir, s.clk)
		if err == nil {
			if a, err := c.Request(ctx, "PING"); err == nil && strings.TrimSpace(a) == "PONG" {
				return c, nil
			}
			_ = c.Close()
		}
		select {
		case <-ctx.Done():
			return nil, errors.New("wifi: the control socket did not answer")
		case <-s.exited:
			return nil, errors.New("wifi: wpa_supplicant ended")
		case <-t.C():
		}
	}
}

func (s *Station) failLocked(reason string, err error) error {
	s.st = Status{Iface: s.plan.Manage, State: StateFailed, Reason: reason}
	return err
}

// stopLocked ends wpa_supplicant: TERMINATE, then a kill after 3 s.
func (s *Station) stopLocked() {
	if !s.running {
		return
	}
	if s.ctrl != nil {
		ctx, cancel := s.clk.WithTimeout(context.Background(), 2*time.Second)
		_, _ = s.ctrl.Request(ctx, "TERMINATE")
		cancel()
		_ = s.ctrl.Close()
		s.ctrl = nil
	}
	kill := s.clk.NewTimer(3 * time.Second)
	defer kill.Stop()
	select {
	case <-s.exited:
	case <-kill.C():
		_ = s.proc.Kill()
		<-s.exited
	}
	s.running, s.proc, s.netID = false, nil, ""
	s.st = Status{Iface: s.plan.Manage, State: StateOff}
}

// Stop ends the station (netd's shutdown).
func (s *Station) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopLocked()
}

// ErrNotRunning is a command while no wpa_supplicant of netd runs (nothing managed, refused or
// failed).
var ErrNotRunning = errors.New("wifi: the station is not running")

// ErrAPMode is a station command while the interface serves the access point.
var ErrAPMode = errors.New("wifi: the interface serves the access point")

// Connect joins the planned network (the settings' SSID and passphrase).
func (s *Station) Connect(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		return ErrNotRunning
	}
	if s.plan.AP != nil {
		return ErrAPMode
	}
	if s.plan.SSID == "" {
		return errors.New("wifi: no network name in the settings")
	}
	return s.connectLocked(ctx, s.plan.network())
}

// Join joins the network n (a scanned or saved one) instead of the settings' one, until the
// settings change or Connect. n passed its checks (Network.Check).
func (s *Station) Join(ctx context.Context, n Network) error {
	if err := n.Check(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		return ErrNotRunning
	}
	if s.plan.AP != nil {
		return ErrAPMode
	}
	return s.connectLocked(ctx, n)
}

// Current is the network last joined and whether the station is connected to it now.
func (s *Station) Current() (Network, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur, s.running && s.st.State == StateConnected
}

// connectLocked replaces netd's one network block and selects it. WPA2-Personal and
// WPA3-Personal (SAE) are both allowed, with management frame protection where the network
// offers it; an empty passphrase is an open network.
func (s *Station) connectLocked(ctx context.Context, p Network) error {
	c := s.ctrl
	if _, err := c.Request(ctx, "REMOVE_NETWORK all"); err != nil {
		return s.cmdFail(err)
	}
	id, err := c.Request(ctx, "ADD_NETWORK")
	id = strings.TrimSpace(id)
	if err != nil || !numeric(id) {
		return s.cmdFail(fmt.Errorf("%w: ADD_NETWORK", ErrCtrl))
	}
	cmds := []string{"SET_NETWORK " + id + " ssid " + hexSSID(p.SSID)}
	switch pass := string(p.Pass); {
	case pass == "":
		cmds = append(cmds, "SET_NETWORK "+id+" key_mgmt NONE")
	case len(pass) == 64:
		cmds = append(cmds, "SET_NETWORK "+id+" key_mgmt WPA-PSK WPA-PSK-SHA256", "SET_NETWORK "+id+" psk "+pass,
			"SET_NETWORK "+id+" ieee80211w 1")
	case p.Sec == "wpa2":
		cmds = append(cmds, "SET_NETWORK "+id+" key_mgmt WPA-PSK", "SET_NETWORK "+id+" psk "+quote(pass),
			"SET_NETWORK "+id+" ieee80211w 1")
	case p.Sec == "wpa3":
		cmds = append(cmds, "SET_NETWORK "+id+" key_mgmt SAE", "SET_NETWORK "+id+" sae_password "+quote(pass),
			"SET_NETWORK "+id+" ieee80211w 2")
	default:
		cmds = append(cmds, "SET_NETWORK "+id+" key_mgmt WPA-PSK WPA-PSK-SHA256 SAE", "SET_NETWORK "+id+" psk "+quote(pass),
			"SET_NETWORK "+id+" sae_password "+quote(pass), "SET_NETWORK "+id+" ieee80211w 1")
	}
	if p.Hidden {
		cmds = append(cmds, "SET_NETWORK "+id+" scan_ssid 1")
	}
	cmds = append(cmds, "SELECT_NETWORK "+id)
	for _, cmd := range cmds {
		if err := c.ok(ctx, cmd); err != nil {
			return s.cmdFail(err)
		}
	}
	s.netID, s.cur = id, p
	s.st.State = StateConnecting
	return nil
}

func (s *Station) cmdFail(err error) error {
	s.st.State, s.st.Reason = StateFailed, "command_failed"
	return err
}

// Disconnect leaves the network; wpa_supplicant keeps running and does not reconnect until
// Connect.
func (s *Station) Disconnect(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		return ErrNotRunning
	}
	if s.plan.AP != nil {
		return ErrAPMode
	}
	if err := s.ctrl.ok(ctx, "DISCONNECT"); err != nil {
		return err
	}
	s.st.State = StateIdle
	return nil
}

// Scan asks the radio for a new scan; the results are the kernel's (nl80211), read as before.
func (s *Station) Scan(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		return ErrNotRunning
	}
	a, err := s.ctrl.Request(ctx, "SCAN")
	if err != nil {
		return err
	}
	switch strings.TrimSpace(a) {
	case "OK", "FAIL-BUSY": // a scan already running is as good
		return nil
	}
	return fmt.Errorf("%w: SCAN", ErrCtrl)
}

// Refresh reads wpa_supplicant's STATUS into the state (called by netd's status answer). While a
// start or a command holds the station, the last state is answered at once (a status read never
// waits for a start of up to 10 s).
func (s *Station) Refresh(ctx context.Context) Status {
	if !s.mu.TryLock() {
		return s.last.Load().(Status)
	}
	defer func() { s.last.Store(s.st); s.mu.Unlock() }()
	if !s.running {
		return s.st
	}
	select {
	case <-s.exited:
		s.running = false
		_ = s.ctrl.Close()
		s.ctrl = nil
		s.st = Status{Iface: s.plan.Manage, State: StateFailed, Reason: "exited"}
		return s.st
	default:
	}
	a, err := s.ctrl.Request(ctx, "STATUS")
	if err != nil {
		s.st.Reason = "no_answer"
		return s.st
	}
	s.fromStatus(parseKV(a))
	return s.st
}

func (s *Station) fromStatus(kv map[string]string) {
	s.st.WPA, s.st.KeyMgmt = kv["wpa_state"], kv["key_mgmt"]
	s.st.SSID, s.st.FreqMHz, s.st.Reason = "", 0, ""
	switch kv["wpa_state"] {
	case "COMPLETED":
		if kv["mode"] == "AP" {
			s.st.State = StateAP
			s.st.SSID = printableSSID(kv["ssid"])
			s.st.FreqMHz, _ = strconv.Atoi(kv["freq"])
			return
		}
		s.st.State = StateConnected
		s.st.SSID = printableSSID(kv["ssid"])
		s.st.FreqMHz, _ = strconv.Atoi(kv["freq"])
	case "DISCONNECTED", "INACTIVE", "INTERFACE_DISABLED":
		s.st.State = StateIdle
	default:
		s.st.State = StateConnecting
	}
}

// parseKV reads "key=value" lines.
func parseKV(a string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(a, "\n") {
		if k, v, ok := strings.Cut(line, "="); ok && len(out) < 64 {
			out[k] = v
		}
	}
	return out
}

// printableSSID keeps wpa_supplicant's escaped SSID text when it is printable ASCII.
func printableSSID(s string) string {
	if len(s) > 4*32 {
		return ""
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return ""
		}
	}
	return s
}

func numeric(s string) bool {
	_, err := strconv.ParseUint(s, 10, 16)
	return err == nil
}

// ExecStarter runs the program in the foreground (no -B), so netd owns and reaps it; its
// output goes to netd's journal. It inherits netd's capabilities (the unit's ambient set).
func ExecStarter(_ context.Context, binary, iface, conf string) (Proc, error) {
	cmd := exec.Command(binary, "-i", iface, "-D", "nl80211", "-c", conf) // #nosec G204 -- a fixed program; iface passed the ifname check, conf is netd's own file
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return execProc{cmd}, nil
}

type execProc struct{ c *exec.Cmd }

func (p execProc) Wait() error { return p.c.Wait() }
func (p execProc) Kill() error { return p.c.Process.Kill() }
