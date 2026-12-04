//go:build !router

package svc

import (
	"context"
	"errors"
	"net/netip"
	"nmb/internal/obs/svclog"
	"slices"
	"strconv"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/wg/register"
	"nmb/internal/wg/wgkey"
	"nmb/platform/linux/wgnl"
)

// Timing (brief N-13 7.3, 4.1).
const (
	callBound      = 5 * time.Second
	reconcileEvery = 60 * time.Second
)

// Service is the server; one call at a time (mu), so add, delete and reconcile never interleave.
type Service struct {
	Clock  clock.Clock
	Store  Store
	Kernel Kernel                       // nil: WireGuard is not supported here (no family)
	Reason string                       // why Kernel is nil
	Synced func() bool                  // the wall clock is synchronised (nil: never trusted)
	Logf   func(code string)            // events: codes and peer names only, never a key or an endpoint
	LogSvc *svclog.Svc                  // the structured log and its run-time level (brief C-03c); nil: none
	Now    func() time.Time             // wall time for created_ts (nil: Clock.Wall)
	Gen    func() (psk, priv wgkey.Key) // key source (nil: wgkey)
	Netd   Netd                         // nil: no firewall inputs are reported (tests)
	// LANFile is nmb-netd's LAN file for the DNS forwarder ("": profiles keep the owner's DNS
	// list only; dns.go).
	LANFile string

	mu     sync.Mutex
	failed string     // the last start's error code, kept until the next start
	fwd    Forwarding // netd's last answer
}

func (s *Service) log(code string) {
	if s.Logf != nil {
		s.Logf(code)
	}
}

func (s *Service) call(ctx context.Context) (context.Context, context.CancelFunc) {
	return s.Clock.WithTimeout(ctx, callBound)
}

// ErrRegister is the error of every change while the register is unreadable (N13-R5).
var ErrRegister = errors.New("wg: peer register invalid")

// Run starts the server when enabled, then reconciles every 60 s until ctx ends.
func (s *Service) Run(ctx context.Context) {
	if s.Kernel == nil {
		s.log("wg_unsupported " + s.Reason)
		<-ctx.Done()
		return
	}
	s.boot(ctx)
	t := s.Clock.NewTicker(reconcileEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
			s.Reconcile(ctx)
		}
	}
}

func (s *Service) boot(ctx context.Context) {
	if !s.Store.Settings().Enabled {
		if idx, _ := s.find(ctx); idx != 0 {
			s.log("vpn_wg_running_while_off")
			s.mu.Lock()
			s.report(ctx, true) // the running link keeps its port (KF-0021)
			s.mu.Unlock()
		}
		return
	}
	if code := s.Start(ctx); code != "" {
		s.log("vpn_wg_start_failed " + code)
	}
}

func (s *Service) find(ctx context.Context) (int32, error) {
	c, cancel := s.call(ctx)
	defer cancel()
	return s.Kernel.Find(c)
}

// Start brings the server up from the register; "" or the error code (KF-0237: success only
// after the read-back).
func (s *Service) Start(ctx context.Context) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	code := s.start(ctx)
	s.failed = code
	if code == "" {
		s.log("vpn_wg_started")
		s.report(ctx, true)
	}
	return code
}

func (s *Service) start(ctx context.Context) string {
	if s.Kernel == nil {
		return "not_supported"
	}
	peers, err := s.Store.Peers()
	if err != nil {
		return "register_invalid"
	}
	key, err := s.serverKey()
	if err != nil {
		return "save_failed"
	}
	set := s.Store.Settings()
	idx, created, code := s.link(ctx)
	if code != "" {
		return code
	}
	if code := s.bringUp(ctx, idx, key, set, active(peers)); code != "" {
		if created {
			c, cancel := s.call(ctx)
			_ = s.Kernel.Delete(c, idx)
			cancel()
		}
		return code
	}
	return s.dropRemoving(peers)
}

// link finds NMB's link or makes it.
func (s *Service) link(ctx context.Context) (int32, bool, string) {
	c, cancel := s.call(ctx)
	defer cancel()
	idx, err := s.Kernel.Find(c)
	if err != nil {
		return 0, false, Code(err)
	}
	if idx != 0 {
		return idx, false, ""
	}
	idx, err = s.Kernel.Create(c)
	if err != nil {
		return 0, false, Code(err)
	}
	return idx, true, ""
}

func (s *Service) bringUp(ctx context.Context, idx int32, key wgkey.Key, set Settings, peers []register.Peer) string {
	c, cancel := s.call(ctx)
	defer cancel()
	port := set.Port
	cfg := wgnl.Config{PrivateKey: &key, ListenPort: &port, ReplacePeers: true}
	for _, p := range peers {
		cfg.Peers = append(cfg.Peers, peerConfig(p))
	}
	if err := s.Kernel.Configure(c, idx, cfg); err != nil {
		return Code(err)
	}
	if err := s.Kernel.Setup(c, idx, serverAddrs(set), s.wantMTU(c)); err != nil {
		return Code(err)
	}
	d, err := s.Kernel.Device(c, idx)
	if err != nil {
		return Code(err)
	}
	if d.PublicKey != key.Public() || d.ListenPort != port || !samePeers(d, peers) {
		return "readback_mismatch"
	}
	return ""
}

func serverAddrs(set Settings) []netip.Prefix {
	out := []netip.Prefix{set.Subnet4}
	if set.Subnet6.IsValid() {
		out = append(out, set.Subnet6)
	}
	return out
}

func peerConfig(p register.Peer) wgnl.PeerConfig {
	psk := p.PSK
	ips := []netip.Prefix{netip.PrefixFrom(p.IPv4, 32)}
	if p.IPv6.IsValid() {
		ips = append(ips, netip.PrefixFrom(p.IPv6, 128))
	}
	return wgnl.PeerConfig{PublicKey: p.PublicKey, PSK: &psk, ReplaceIPs: true, AllowedIPs: ips}
}

func active(peers []register.Peer) []register.Peer {
	return slices.DeleteFunc(slices.Clone(peers), func(p register.Peer) bool { return p.State != register.StateActive })
}

// samePeers: the device holds exactly the register's active peers with their addresses.
func samePeers(d wgnl.Device, peers []register.Peer) bool {
	if len(d.Peers) != len(peers) {
		return false
	}
	for _, p := range peers {
		i := slices.IndexFunc(d.Peers, func(k wgnl.Peer) bool { return k.PublicKey == p.PublicKey })
		if i < 0 || !d.Peers[i].HasPSK || !slices.Equal(sortedIPs(d.Peers[i].AllowedIPs), sortedIPs(peerConfig(p).AllowedIPs)) {
			return false
		}
	}
	return true
}

func sortedIPs(in []netip.Prefix) []netip.Prefix {
	out := slices.Clone(in)
	slices.SortFunc(out, func(a, b netip.Prefix) int { return a.Addr().Compare(b.Addr()) })
	return out
}

// dropRemoving deletes the entries no device holds any more (after REPLACE_PEERS or a stop).
func (s *Service) dropRemoving(peers []register.Peer) string {
	kept := active(peers)
	if len(kept) == len(peers) {
		return ""
	}
	if s.Store.SavePeers(kept) != nil {
		return "save_failed"
	}
	return ""
}

func (s *Service) serverKey() (wgkey.Key, error) {
	k, ok, err := s.Store.ServerKey()
	if err != nil || ok {
		return k, err
	}
	k = wgkey.Generate()
	return k, s.Store.SaveServerKey(k)
}

// Stop deletes the link; "" only when it is gone.
func (s *Service) Stop(ctx context.Context) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Kernel == nil {
		return "not_supported"
	}
	s.report(ctx, false) // netd closes the port and stops forwarding first (4.1)
	c, cancel := s.call(ctx)
	defer cancel()
	idx, err := s.Kernel.Find(c)
	if err != nil {
		return Code(err)
	}
	if idx != 0 {
		if err := s.Kernel.Delete(c, idx); err != nil {
			return Code(err)
		}
		if idx, err := s.Kernel.Find(c); err != nil || idx != 0 {
			return "readback_mismatch"
		}
	}
	s.log("vpn_wg_stopped")
	if peers, err := s.Store.Peers(); err == nil {
		return s.dropRemoving(peers)
	}
	return ""
}

// wantMTU is the link's MTU for the uplink now (MTU when it cannot be read).
func (s *Service) wantMTU(ctx context.Context) uint32 {
	up, err := s.Kernel.UplinkMTU(ctx)
	if err != nil {
		return MTU
	}
	return MTUFor(up)
}

// followMTU sets the link's MTU again when the uplink's changed (N13-R6: a PPPoE link that came
// up later, a new default route).
func (s *Service) followMTU(ctx context.Context, idx int32) {
	up, err := s.Kernel.UplinkMTU(ctx)
	if err != nil {
		return
	}
	want := MTUFor(up)
	if have, err := s.Kernel.LinkMTU(ctx, idx); err != nil || have == want {
		return
	}
	if s.Kernel.SetMTU(ctx, idx, want) == nil {
		s.log("vpn_wg_mtu " + strconv.FormatUint(uint64(want), 10))
	}
}

// Reconcile makes the running device match the register (4.1): removing entries first, then
// the active set with REPLACE_PEERS when anything differs.
func (s *Service) Reconcile(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Kernel == nil {
		return
	}
	idx, err := s.find(ctx)
	if err == nil {
		s.report(ctx, idx != 0) // also while off: a running link keeps its port (KF-0021); netd may have restarted
	}
	if err != nil || idx == 0 || !s.Store.Settings().Enabled {
		return
	}
	peers, err := s.Store.Peers()
	if err != nil {
		return
	}
	c, cancel := s.call(ctx)
	defer cancel()
	d, err := s.Kernel.Device(c, idx)
	if err != nil {
		return
	}
	s.followMTU(c, idx)
	if !samePeers(d, active(peers)) {
		cfg := wgnl.Config{ReplacePeers: true}
		for _, p := range active(peers) {
			cfg.Peers = append(cfg.Peers, peerConfig(p))
		}
		if s.Kernel.Configure(c, idx, cfg) != nil {
			return
		}
		s.log("vpn_wg_reconciled")
	}
	_ = s.dropRemoving(peers)
}
