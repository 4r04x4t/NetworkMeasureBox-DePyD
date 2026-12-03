// Package register is the WireGuard peer register of brief N-13 4.3: the file peers.json, read
// as outside input (a broken file is "register invalid", never an empty list: N13-R5), and the
// address allocation from the configured subnets only (N13-R4). Under the owner's rule
// (orchestrator 2026-12-03, Q1 answer c) the register never holds a client's private key: the
// profile is shown once when the peer is made.
package register

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"

	"nmb/internal/wg/profile"
	"nmb/internal/wg/wgkey"
)

// Bounds and the format name.
const (
	Format   = "nmb-wg-peers/1"
	MaxFile  = 256 << 10
	MaxPeers = 250
)

// Peer states.
const (
	StateActive   = "active"
	StateRemoving = "removing"
)

// ErrInvalid is the error of a register that cannot be used.
var ErrInvalid = errors.New("register: invalid")

// Peer is one client.
type Peer struct {
	Name      string
	IPv4      netip.Addr
	IPv6      netip.Addr
	PublicKey wgkey.Key
	PSK       wgkey.Key
	Created   int64 // UTC ms
	State     string
}

// record is the file form of a Peer (keys as text: the file is the service's own, 0600).
type record struct {
	Name      string `json:"name"`
	IPv4      string `json:"ipv4"`
	IPv6      string `json:"ipv6,omitempty"`
	PublicKey string `json:"public_key"`
	PSK       string `json:"preshared_key"`
	Created   int64  `json:"created_ts"`
	State     string `json:"state"`
}

type file struct {
	Format string   `json:"format"`
	Peers  []record `json:"peers"`
}

// Marshal is the file text of peers.
func Marshal(peers []Peer) ([]byte, error) {
	f := file{Format: Format, Peers: make([]record, 0, len(peers))}
	for _, p := range peers {
		r := record{Name: p.Name, IPv4: p.IPv4.String(), PublicKey: p.PublicKey.Reveal(), PSK: p.PSK.Reveal(), Created: p.Created, State: p.State}
		if p.IPv6.IsValid() {
			r.IPv6 = p.IPv6.String()
		}
		f.Peers = append(f.Peers, r)
	}
	b, err := json.MarshalIndent(f, "", " ")
	if err != nil || len(b) > MaxFile {
		return nil, ErrInvalid
	}
	return append(b, '\n'), nil
}

// Parse reads the file; any fault is ErrInvalid with the reason (never an empty list).
func Parse(b []byte) ([]Peer, error) {
	if len(b) > MaxFile {
		return nil, fmt.Errorf("%w: over %d bytes", ErrInvalid, MaxFile)
	}
	var f file
	d := json.NewDecoder(bytes.NewReader(b))
	if err := d.Decode(&f); err != nil || d.More() {
		return nil, fmt.Errorf("%w: not one JSON object", ErrInvalid)
	}
	if f.Format != Format || len(f.Peers) > MaxPeers {
		return nil, fmt.Errorf("%w: format or peer count", ErrInvalid)
	}
	out := make([]Peer, 0, len(f.Peers))
	for i, r := range f.Peers {
		p, err := r.peer()
		if err != nil {
			return nil, fmt.Errorf("%w: peer %d: %v", ErrInvalid, i, err)
		}
		if err := Unique(out, p); err != nil {
			return nil, fmt.Errorf("%w: peer %d: %v", ErrInvalid, i, err)
		}
		out = append(out, p)
	}
	return out, nil
}

func (r record) peer() (Peer, error) {
	p := Peer{Name: r.Name, Created: r.Created, State: r.State}
	var err error
	if !profile.ValidName32(r.Name) || (r.State != StateActive && r.State != StateRemoving) || r.Created < 0 {
		return p, errors.New("name, state or time")
	}
	if p.IPv4, err = netip.ParseAddr(r.IPv4); err != nil || !p.IPv4.Is4() {
		return p, errors.New("ipv4")
	}
	if r.IPv6 != "" {
		if p.IPv6, err = netip.ParseAddr(r.IPv6); err != nil || !p.IPv6.Is6() || p.IPv6.Is4In6() || p.IPv6.Zone() != "" {
			return p, errors.New("ipv6")
		}
	}
	if p.PublicKey, err = wgkey.Parse(r.PublicKey); err != nil || p.PublicKey.IsZero() {
		return p, errors.New("public key")
	}
	if p.PSK, err = wgkey.Parse(r.PSK); err != nil {
		return p, errors.New("preshared key")
	}
	return p, nil
}

// Errors of Unique.
var (
	ErrNameTaken = errors.New("register: name in use")
	ErrAddrTaken = errors.New("register: address in use")
	ErrKeyTaken  = errors.New("register: public key in use")
)

// Unique checks p against peers: name, addresses and public key are each held once.
func Unique(peers []Peer, p Peer) error {
	for _, o := range peers {
		switch {
		case o.Name == p.Name:
			return ErrNameTaken
		case o.PublicKey == p.PublicKey:
			return ErrKeyTaken
		case o.IPv4 == p.IPv4, p.IPv6.IsValid() && o.IPv6 == p.IPv6:
			return ErrAddrTaken
		}
	}
	return nil
}
