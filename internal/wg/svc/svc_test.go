//go:build !router

package svc

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nmb/internal/testbed/clock"
	"nmb/internal/wg/register"
	"nmb/internal/wg/wgkey"
	"nmb/platform"
	"nmb/platform/linux/wgnl"
)

// fakeKernel is an in-memory device with error injection per call.
type fakeKernel struct {
	idx       int32
	dev       wgnl.Device
	calls     []string
	failCfg   error
	failDump  error
	failFind  error
	configs   []wgnl.Config
	addrs     []netip.Prefix
	handshake int64
	uplink    uint32 // the default route's link MTU; 0: none
	mtu       uint32 // NMB's link
}

func (k *fakeKernel) UplinkMTU(context.Context) (uint32, error)      { return k.uplink, nil }
func (k *fakeKernel) LinkMTU(context.Context, int32) (uint32, error) { return k.mtu, nil }
func (k *fakeKernel) SetMTU(_ context.Context, _ int32, m uint32) error {
	k.calls, k.mtu = append(k.calls, "mtu"), m
	return nil
}

func (k *fakeKernel) Find(context.Context) (int32, error) {
	k.calls = append(k.calls, "find")
	return k.idx, k.failFind
}
func (k *fakeKernel) Create(context.Context) (int32, error) {
	k.calls = append(k.calls, "create")
	k.idx = 9
	return k.idx, nil
}
func (k *fakeKernel) Delete(context.Context, int32) error {
	k.calls = append(k.calls, "delete")
	k.idx, k.dev = 0, wgnl.Device{}
	return nil
}
func (k *fakeKernel) Setup(_ context.Context, _ int32, a []netip.Prefix, mtu uint32) error {
	k.calls, k.addrs, k.mtu = append(k.calls, "setup"), a, mtu
	return nil
}
func (k *fakeKernel) Configure(_ context.Context, _ int32, c wgnl.Config) error {
	k.calls = append(k.calls, "configure")
	if k.failCfg != nil {
		return k.failCfg
	}
	k.configs = append(k.configs, c)
	if c.PrivateKey != nil {
		k.dev.PublicKey = c.PrivateKey.Public()
	}
	if c.ListenPort != nil {
		k.dev.ListenPort = *c.ListenPort
	}
	if c.ReplacePeers {
		k.dev.Peers = nil
	}
	for _, p := range c.Peers {
		k.dev.Peers = slices.DeleteFunc(k.dev.Peers, func(x wgnl.Peer) bool { return x.PublicKey == p.PublicKey })
		if !p.Remove {
			k.dev.Peers = append(k.dev.Peers, wgnl.Peer{PublicKey: p.PublicKey, HasPSK: p.PSK != nil, AllowedIPs: p.AllowedIPs, Handshake: k.handshake})
		}
	}
	return nil
}
func (k *fakeKernel) Device(context.Context, int32) (wgnl.Device, error) {
	k.calls = append(k.calls, "device")
	return k.dev, k.failDump
}

func (k *fakeKernel) count(c string) int {
	n := 0
	for _, x := range k.calls {
		if x == c {
			n++
		}
	}
	return n
}

func newSvc(t *testing.T) (*Service, *fakeKernel, *clock.FakeClock) {
	t.Helper()
	clk := clock.New(time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC), time.UTC)
	k := &fakeKernel{}
	return &Service{Clock: clk, Store: Store{Dir: t.TempDir()}, Kernel: k, Synced: func() bool { return true }}, k, clk
}

func add(t *testing.T, s *Service, name string) *Issued {
	t.Helper()
	out, code := s.Add(context.Background(), AddRequest{Name: name, Endpoint: "192.0.2.10"})
	if code != "" {
		t.Fatalf("add %s: %s", name, code)
	}
	return out
}

// T-LIFE-1, T-LIFE-7: start sets key, port and the whole list in one change with REPLACE_PEERS
// and reads it back; an add while off makes no kernel change.
func TestStartAndOff(t *testing.T) {
	s, k, _ := newSvc(t)
	out := add(t, s, "phone")
	if out.Applied || k.count("configure") != 0 || k.count("create") != 0 {
		t.Fatal("an add while off touched the kernel")
	}
	if code := s.Start(context.Background()); code != "" {
		t.Fatal(code)
	}
	c := k.configs[0]
	if len(k.configs) != 1 || !c.ReplacePeers || c.PrivateKey == nil || *c.ListenPort != DefaultPort || len(c.Peers) != 1 {
		t.Fatalf("%+v", k.configs)
	}
	if len(k.addrs) != 2 || k.addrs[0] != DefaultSubnet4 {
		t.Fatal(k.addrs)
	}
	out = add(t, s, "laptop")
	if !out.Applied || k.configs[1].ReplacePeers || len(k.configs[1].Peers) != 1 {
		t.Fatal("an add while running must touch only its peer")
	}
}

// The one-time profile: a private key in the profile, none in any file; the QR is the profile.
func TestIssuedOnce(t *testing.T) {
	s, _, _ := newSvc(t)
	out := add(t, s, "phone")
	if !strings.Contains(out.Profile, "PrivateKey = ") || len(out.QRPNG) == 0 || out.OwnKey {
		t.Fatal("no profile")
	}
	priv := strings.TrimSpace(strings.SplitN(strings.SplitN(out.Profile, "PrivateKey = ", 2)[1], "\n", 2)[0])
	files, _ := os.ReadDir(s.Store.Dir)
	for _, f := range files {
		b, _ := os.ReadFile(filepath.Join(s.Store.Dir, f.Name()))
		if strings.Contains(string(b), priv) {
			t.Fatalf("the client key is kept in %s", f.Name())
		}
		if st, _ := os.Stat(filepath.Join(s.Store.Dir, f.Name())); st.Mode().Perm() != 0o600 {
			t.Fatalf("%s is %v", f.Name(), st.Mode())
		}
	}
	st := s.Status(context.Background())
	b, _ := json.Marshal(st)
	if strings.Contains(string(b), priv) || strings.Contains(string(b), "preshared") {
		t.Fatal("the status carries a secret")
	}
}

// T-ADD-REFUSE-1..4: each refusal writes nothing.
func TestAddRefusals(t *testing.T) {
	s, _, _ := newSvc(t)
	add(t, s, "phone")
	srv, _, _ := s.Store.ServerKey()
	other := wgkey.Generate().Public()
	cases := []struct {
		r    AddRequest
		code string
	}{
		{AddRequest{Name: "Bad", Endpoint: "192.0.2.1"}, "invalid"},
		{AddRequest{Name: "phone", Endpoint: "192.0.2.1"}, "exists"},
		{AddRequest{Name: "x", Endpoint: "192.0.2.1", PublicKey: srv.Public().Reveal()}, "invalid"},
		{AddRequest{Name: "x", Endpoint: "192.0.2.1", PublicKey: "nope"}, "invalid"},
		{AddRequest{Name: "x"}, "not_configured"},
		{AddRequest{Name: "x", Endpoint: "a b"}, "invalid"},
	}
	for _, c := range cases {
		if out, code := s.Add(context.Background(), c.r); code != c.code || out != nil {
			t.Fatalf("%+v: %q", c.r, code)
		}
	}
	out, code := s.Add(context.Background(), AddRequest{Name: "own", Endpoint: "192.0.2.1", PublicKey: other.Reveal()})
	if code != "" || !out.OwnKey || strings.Contains(out.Profile, "PrivateKey") {
		t.Fatal("device key")
	}
	if _, code := s.Add(context.Background(), AddRequest{Name: "own2", Endpoint: "192.0.2.1", PublicKey: other.Reveal()}); code != "exists" {
		t.Fatal("a key twice:", code)
	}
	peers, _ := s.Store.Peers()
	if len(peers) != 2 {
		t.Fatal(len(peers))
	}
	if err := os.WriteFile(filepath.Join(s.Store.Dir, filePeers), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, code := s.Add(context.Background(), AddRequest{Name: "y", Endpoint: "192.0.2.1"}); code != "register_invalid" {
		t.Fatal("broken register read as empty:", code)
	}
	if _, code := s.Delete(context.Background(), "phone"); code != "register_invalid" {
		t.Fatal(code)
	}
	if s.Start(context.Background()) != "register_invalid" || s.Status(context.Background()).Register != "invalid" {
		t.Fatal("start on a broken register")
	}
}

// T-LIFE-6: a refused change undoes the add; an unknown outcome leaves "removing", which blocks
// the name until reconcile removed the key.
func TestAddFailures(t *testing.T) {
	s, k, _ := newSvc(t)
	if s.Start(context.Background()) != "" {
		t.Fatal("start")
	}
	k.failCfg = &platform.Error{Code: "refused"}
	if _, code := s.Add(context.Background(), AddRequest{Name: "a", Endpoint: "192.0.2.1"}); code != "apply_failed" {
		t.Fatal(code)
	}
	if p, _ := s.Store.Peers(); len(p) != 0 {
		t.Fatal("refused peer kept")
	}
	k.failCfg, k.failDump = nil, &platform.Error{Code: "timeout"}
	if _, code := s.Add(context.Background(), AddRequest{Name: "a", Endpoint: "192.0.2.1"}); code != "apply_failed" {
		t.Fatal(code)
	}
	if _, code := s.Add(context.Background(), AddRequest{Name: "a", Endpoint: "192.0.2.1"}); code != "removing" {
		t.Fatal("name not held while removing:", code)
	}
	k.failDump = nil
	if err := s.Store.SaveSettings(Settings{Enabled: true, Port: DefaultPort, Subnet4: DefaultSubnet4, Subnet6: DefaultSubnet6, DNS: DefaultDNS}); err != nil {
		t.Fatal(err)
	}
	s.Reconcile(context.Background())
	if p, _ := s.Store.Peers(); len(p) != 0 || len(k.dev.Peers) != 0 {
		t.Fatalf("reconcile left %d entries, %d kernel peers", len(p), len(k.dev.Peers))
	}
}

// T-REVOKE-1, -2, -5: delete removes the key from the device and the register; a failed removal
// keeps "removing" and the next start leaves it out; delete while off makes no kernel call.
func TestRevoke(t *testing.T) {
	s, k, _ := newSvc(t)
	add(t, s, "a")
	add(t, s, "b")
	n := len(k.calls)
	if applied, code := s.Delete(context.Background(), "a"); code != "" || applied || k.count("configure") != 0 || len(k.calls) != n+1 {
		t.Fatal("delete while off")
	}
	if _, code := s.Delete(context.Background(), "a"); code != "not_found" {
		t.Fatal(code)
	}
	_ = s.Start(context.Background())
	k.failCfg = errors.New("x")
	if _, code := s.Delete(context.Background(), "b"); code != "apply_failed" {
		t.Fatal(code)
	}
	k.failCfg = nil
	if p, _ := s.Store.Peers(); len(p) != 1 || p[0].State != register.StateRemoving {
		t.Fatal("not kept as removing")
	}
	if s.Start(context.Background()) != "" || len(k.dev.Peers) != 0 {
		t.Fatal("a removing peer went back into the kernel")
	}
	if p, _ := s.Store.Peers(); len(p) != 0 {
		t.Fatal("removing entry kept after start")
	}
	add(t, s, "c")
	if applied, code := s.Delete(context.Background(), "c"); code != "" || !applied || len(k.dev.Peers) != 0 {
		t.Fatal("delete while running")
	}
}

// T-REVOKE-3: a key someone else put on NMB's link is removed by reconcile.
func TestReconcileForeignPeer(t *testing.T) {
	s, k, _ := newSvc(t)
	_ = s.Call(context.Background(), Request{Verb: "start"})
	add(t, s, "a")
	k.dev.Peers = append(k.dev.Peers, wgnl.Peer{PublicKey: wgkey.Generate()})
	s.Reconcile(context.Background())
	if len(k.dev.Peers) != 1 {
		t.Fatal("foreign peer kept")
	}
}

// T-STAT-1, -2: before anything, no key, nothing running, no counts; the status makes no key.
func TestStatusOff(t *testing.T) {
	s, _, _ := newSvc(t)
	st := s.Status(context.Background())
	if st.ServerKey != nil || st.State != "off" || st.Online != nil || st.Link != nil {
		t.Fatalf("%+v", st)
	}
	if _, ok, _ := s.Store.ServerKey(); ok {
		t.Fatal("the status made a key")
	}
}

// T-STAT-3..8: the 180 s boundary; null on an unsynchronised clock; running_while_off; stop.
func TestStatusRunning(t *testing.T) {
	s, k, clk := newSvc(t)
	_ = s.Call(context.Background(), Request{Verb: "start"})
	k.handshake = clk.Wall().Add(-179 * time.Second).UnixMilli()
	add(t, s, "a")
	st := s.Status(context.Background())
	p := st.Peers[0]
	if st.State != "running" || p.Online == nil || !*p.Online || *p.AgeS != 179 || *st.Online != 1 || p.Rx == nil {
		t.Fatalf("%+v %+v", st, p)
	}
	clk.Advance(time.Second)
	if p := s.Status(context.Background()).Peers[0]; *p.Online {
		t.Fatal("online at 180 s")
	}
	s.Synced = func() bool { return false }
	st = s.Status(context.Background())
	if p := st.Peers[0]; p.Handshake != nil || p.Online != nil || st.Online != nil || st.ClockSynced {
		t.Fatal("handshake shown on an unsynchronised clock")
	}
	_ = s.Store.SaveSettings(Defaults())
	if st := s.Status(context.Background()); st.Mismatch != "running_while_off" {
		t.Fatal("no mismatch")
	}
	if rep := s.Call(context.Background(), Request{Verb: "stop"}); !rep.OK || s.Status(context.Background()).State != "off" {
		t.Fatal("stop")
	}
}

// Without the kernel family every change is not_supported.
func TestUnsupported(t *testing.T) {
	s, _, _ := newSvc(t)
	s.Kernel, s.Reason = nil, "no_kernel_module"
	if _, code := s.Add(context.Background(), AddRequest{Name: "a", Endpoint: "192.0.2.1"}); code != "not_supported" {
		t.Fatal(code)
	}
	if s.Start(context.Background()) != "not_supported" || s.Status(context.Background()).Supported {
		t.Fatal("start")
	}
	if rep := s.Call(context.Background(), Request{Verb: "nope"}); rep.Code != "invalid" {
		t.Fatal("unknown verb")
	}
}

// N13-R6: the link's MTU is the uplink's − 80 within 1280..1420, set at the start and followed.
func TestMTUFollowsUplink(t *testing.T) {
	for up, want := range map[uint32]uint32{0: 1420, 1500: 1420, 9000: 1420, 1492: 1412, 1400: 1320, 1300: 1280, 576: 1280} {
		if got := MTUFor(up); got != want {
			t.Errorf("%d: %d", up, got)
		}
	}
	s, k, _ := newSvc(t)
	k.uplink = 1492
	if code := s.Start(context.Background()); code != "" || k.mtu != 1412 {
		t.Fatalf("%q %d", code, k.mtu)
	}
	if err := s.Store.SaveSettings(Settings{Enabled: true, Port: DefaultPort, Subnet4: DefaultSubnet4, Subnet6: DefaultSubnet6, DNS: DefaultDNS}); err != nil {
		t.Fatal(err)
	}
	k.uplink = 1500
	s.Reconcile(context.Background())
	if k.mtu != 1420 || k.count("mtu") != 1 {
		t.Fatalf("%d %v", k.mtu, k.calls)
	}
	s.Reconcile(context.Background())
	if k.count("mtu") != 1 {
		t.Fatal("set again without a change")
	}
}
