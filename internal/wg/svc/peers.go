//go:build !router

package svc

import (
	"context"
	"errors"
	"slices"

	"nmb/internal/qr"
	"nmb/internal/wg/profile"
	"nmb/internal/wg/register"
	"nmb/internal/wg/wgkey"
	"nmb/platform/linux/wgnl"
)

// AddRequest is a new peer (brief N-13 5).
type AddRequest struct {
	Name      string
	Endpoint  string // hostport; "": the setting's public endpoint
	PublicKey string // the device's own key; "": the box makes the key pair
}

// Issued is what an add hands out once: the profile and its QR code. It is never stored.
type Issued struct {
	Profile  string   `json:"profile"`
	QRPNG    []byte   `json:"qr_png"`
	QRRows   []string `json:"qr_rows"`
	OwnKey   bool     `json:"device_key"` // the device brings its key: no PrivateKey line
	Applied  bool     `json:"applied"`    // false: the server is off; the peer goes in at the next start
	PeerName string   `json:"name"`
}

// Add makes a peer; the code is "" or one of invalid, exists, removing, full,
// not_configured, register_invalid, save_failed, apply_failed.
func (s *Service) Add(ctx context.Context, r AddRequest) (*Issued, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Kernel == nil {
		return nil, "not_supported"
	}
	set := s.Store.Settings()
	ep, code := endpointOf(r.Endpoint, set)
	if code != "" || !profile.ValidName32(r.Name) {
		return nil, firstCode(code, "invalid")
	}
	peers, err := s.Store.Peers()
	if err != nil {
		return nil, "register_invalid"
	}
	key, err := s.serverKey()
	if err != nil {
		return nil, "save_failed"
	}
	p, priv, code := s.newPeer(r, set, peers, key)
	if code != "" {
		return nil, code
	}
	text, err := profile.Write(profile.Input{Name: p.Name, PrivateKey: priv, IPv4: p.IPv4, IPv6: p.IPv6, DNS: s.profileDNS(set), ServerKey: key.Public(), PSK: p.PSK, Endpoint: ep})
	if err != nil {
		return nil, "invalid"
	}
	out, err := issue(text)
	if err != nil {
		return nil, "internal"
	}
	out.OwnKey, out.PeerName = priv == nil, p.Name
	if s.Store.SavePeers(append(slices.Clone(peers), p)) != nil {
		return nil, "save_failed"
	}
	applied, code := s.addToKernel(ctx, p, peers)
	if code != "" {
		return nil, code
	}
	out.Applied = applied
	s.log("vpn_wg_peer_added " + p.Name)
	return out, ""
}

func firstCode(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func endpointOf(v string, set Settings) (profile.Endpoint, string) {
	if v == "" {
		v = set.PublicEndpoint
	}
	if v == "" {
		return profile.Endpoint{}, "not_configured"
	}
	ep, ok := profile.ParseHostPort(v, set.Port)
	if !ok {
		return profile.Endpoint{}, "invalid"
	}
	return ep, ""
}

func (s *Service) newPeer(r AddRequest, set Settings, peers []register.Peer, server wgkey.Key) (register.Peer, *wgkey.Key, string) {
	var priv *wgkey.Key
	psk, made := s.keys()
	pub := made.Public()
	if r.PublicKey != "" {
		k, err := wgkey.Parse(r.PublicKey)
		if err != nil || k.IsZero() || k == server.Public() {
			return register.Peer{}, nil, "invalid"
		}
		pub = k
	} else {
		priv = &made
	}
	if i := slices.IndexFunc(peers, func(p register.Peer) bool { return p.Name == r.Name }); i >= 0 {
		if peers[i].State == register.StateRemoving {
			return register.Peer{}, nil, "removing"
		}
		return register.Peer{}, nil, "exists"
	}
	if len(peers) >= register.MaxPeers {
		return register.Peer{}, nil, "full"
	}
	v4, err := register.Next4(set.Subnet4, peers)
	if err != nil {
		return register.Peer{}, nil, "full"
	}
	v6, err := register.Next6(set.Subnet6, set.Subnet4, v4, peers)
	if err != nil {
		return register.Peer{}, nil, "full"
	}
	p := register.Peer{Name: r.Name, IPv4: v4, IPv6: v6, PublicKey: pub, PSK: psk, Created: s.now().UnixMilli(), State: register.StateActive}
	if err := register.Unique(peers, p); err != nil {
		return register.Peer{}, nil, "exists"
	}
	return p, priv, ""
}

func (s *Service) keys() (psk, priv wgkey.Key) {
	if s.Gen != nil {
		return s.Gen()
	}
	return wgkey.GeneratePSK(), wgkey.Generate()
}

func issue(text []byte) (*Issued, error) {
	bm, err := qr.Encode(text)
	if err != nil {
		return nil, err
	}
	png, err := bm.PNG()
	if err != nil {
		return nil, err
	}
	return &Issued{Profile: string(text), QRPNG: png, QRRows: bm.Rows()}, nil
}

// addToKernel puts one peer into a running device (no REPLACE_PEERS: no other client is
// touched) and reads it back; on failure the add is undone (4.4).
func (s *Service) addToKernel(ctx context.Context, p register.Peer, before []register.Peer) (bool, string) {
	if s.Kernel == nil {
		return false, ""
	}
	c, cancel := s.call(ctx)
	defer cancel()
	idx, err := s.Kernel.Find(c)
	if err != nil || idx == 0 {
		return false, "" // off (or unreadable: the next start sets the whole list)
	}
	if err := s.Kernel.Configure(c, idx, wgnl.Config{Peers: []wgnl.PeerConfig{peerConfig(p)}}); err != nil {
		_ = s.Store.SavePeers(before)
		return false, "apply_failed"
	}
	d, err := s.Kernel.Device(c, idx)
	if err != nil {
		p.State = register.StateRemoving // unknown whether the kernel holds it: reconcile removes it
		_ = s.Store.SavePeers(append(slices.Clone(before), p))
		return false, "apply_failed"
	}
	if !slices.ContainsFunc(d.Peers, func(k wgnl.Peer) bool { return k.PublicKey == p.PublicKey }) {
		_ = s.Store.SavePeers(before)
		return false, "apply_failed"
	}
	return true, ""
}

// ErrNotFound is the error of an unknown peer name.
var ErrNotFound = errors.New("wg: no such peer")

// Delete revokes a peer (4.4): marked removing, removed from the device, read back, then gone
// from the register with its keys. applied is false when the server was off.
func (s *Service) Delete(ctx context.Context, name string) (bool, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !profile.ValidName32(name) {
		return false, "invalid"
	}
	peers, err := s.Store.Peers()
	if err != nil {
		return false, "register_invalid"
	}
	i := slices.IndexFunc(peers, func(p register.Peer) bool { return p.Name == name })
	if i < 0 {
		return false, "not_found"
	}
	peers[i].State = register.StateRemoving
	if s.Store.SavePeers(peers) != nil {
		return false, "save_failed"
	}
	applied, code := s.removeFromKernel(ctx, peers[i].PublicKey)
	if code != "" {
		return false, code
	}
	if s.Store.SavePeers(slices.Delete(peers, i, i+1)) != nil {
		return false, "save_failed"
	}
	s.log("vpn_wg_peer_removed " + name)
	return applied, ""
}

func (s *Service) removeFromKernel(ctx context.Context, pub wgkey.Key) (bool, string) {
	if s.Kernel == nil {
		return false, ""
	}
	c, cancel := s.call(ctx)
	defer cancel()
	idx, err := s.Kernel.Find(c)
	if err != nil {
		return false, "apply_failed"
	}
	if idx == 0 {
		return false, "" // no device can hold the peer: the revocation holds already
	}
	if err := s.Kernel.Configure(c, idx, wgnl.Config{Peers: []wgnl.PeerConfig{{PublicKey: pub, Remove: true}}}); err != nil {
		return false, "apply_failed"
	}
	d, err := s.Kernel.Device(c, idx)
	if err != nil || slices.ContainsFunc(d.Peers, func(k wgnl.Peer) bool { return k.PublicKey == pub }) {
		return false, "apply_failed"
	}
	return true, ""
}
