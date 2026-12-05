//go:build !router

// Package wgnl is the Linux WireGuard backend of brief N-13 6.1 (backend linux-wireguard-genl)
// on the native netlink codec of platform/linux/nl, in place of wgctrl (brief 3.4: "an own
// client stays the fallback"): no unsafe cast, no new module, and the timespec read by length.
// It talks to the generic netlink family "wireguard" (linux/wireguard.h) and needs
// CAP_NET_ADMIN. It never returns a private or preshared key: a dump says only whether a peer
// has a preshared key.
package wgnl

import (
	"context"
	"encoding/binary"
	"net/netip"

	"golang.org/x/sys/unix"

	"nmb/internal/wg/wgkey"
	"nmb/platform"
	"nmb/platform/linux/nl"
)

// linux/wireguard.h (UAPI, GPL-2.0 WITH Linux-syscall-note OR MIT).
const (
	familyName    = "wireguard"
	cmdGetDevice  = 0
	cmdSetDevice  = 1
	genlVersion   = 1
	devIfindex    = 1
	devIfname     = 2
	devPrivateKey = 3
	devPublicKey  = 4
	devFlags      = 5
	devListenPort = 6
	devPeers      = 8
	devFReplace   = 1 // WGDEVICE_F_REPLACE_PEERS

	peerPublicKey  = 1
	peerPSK        = 2
	peerFlags      = 3
	peerEndpoint   = 4
	peerKeepalive  = 5
	peerHandshake  = 6
	peerRxBytes    = 7
	peerTxBytes    = 8
	peerAllowedIPs = 9
	peerFRemove    = 1 // WGPEER_F_REMOVE_ME
	peerFReplaceIP = 2 // WGPEER_F_REPLACE_ALLOWEDIPS
	peerFUpdate    = 4 // WGPEER_F_UPDATE_ONLY

	aipFamily = 1
	aipAddr   = 2
	aipCIDR   = 3
)

// Peer is one peer of a dump.
type Peer struct {
	PublicKey  wgkey.Key
	HasPSK     bool
	Endpoint   netip.AddrPort // invalid: none
	Keepalive  uint16
	Handshake  int64 // UTC ms; 0: never
	RxBytes    uint64
	TxBytes    uint64
	AllowedIPs []netip.Prefix
}

// Device is a dump of one WireGuard link.
type Device struct {
	Index      int32
	Name       string
	PublicKey  wgkey.Key // zero: no private key set
	ListenPort uint16
	Peers      []Peer
}

// PeerConfig is one peer of a change.
type PeerConfig struct {
	PublicKey  wgkey.Key
	Remove     bool
	UpdateOnly bool
	PSK        *wgkey.Key // nil: unchanged
	Keepalive  *uint16
	Endpoint   netip.AddrPort // invalid: unchanged
	ReplaceIPs bool
	AllowedIPs []netip.Prefix
}

// Config is one change of a device.
type Config struct {
	PrivateKey   *wgkey.Key
	ListenPort   *uint16
	ReplacePeers bool
	Peers        []PeerConfig
}

// Backend holds one NETLINK_GENERIC socket in the opener's network namespace.
type Backend struct {
	c      *nl.Conn
	family uint16
}

// Open dials and resolves the family; a kernel without WireGuard is the error not_found.
func Open(ctx context.Context) (*Backend, error) {
	c, err := nl.Dial(unix.NETLINK_GENERIC)
	if err != nil {
		return nil, err
	}
	f, err := c.FamilyByName(ctx, familyName)
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	return &Backend{c: c, family: f.ID}, nil
}

// Close closes the socket.
func (b *Backend) Close() error { return b.c.Close() }

func invalid(op, reason string) error {
	return &platform.Error{Op: op, Object: "NETLINK_GENERIC", Code: "invalid", Reason: reason}
}

// Configure sends one change for the link index (one message: up to 250 peers fit well inside
// the socket's send buffer, so no fragmentation is needed).
func (b *Backend) Configure(ctx context.Context, index int32, cfg Config) error {
	const op = "wireguard set device"
	if index <= 0 {
		return invalid(op, "link index")
	}
	body, err := encodeConfig(binary.NativeEndian, index, cfg)
	if err != nil {
		return invalid(op, err.Error())
	}
	_, err = b.c.Execute(ctx, op, nl.Message{Header: nl.Header{Type: b.family}, Data: body})
	return err
}

// Device dumps the link index; a link that is not WireGuard is not_found or refused.
func (b *Backend) Device(ctx context.Context, index int32) (Device, error) {
	const op = "wireguard get device"
	if index <= 0 {
		return Device{}, invalid(op, "link index")
	}
	body, err := nl.NewBuilder(binary.NativeEndian).Raw(nl.GenlHeader(cmdGetDevice, genlVersion)).Uint32(devIfindex, uint32(index)).Done() // #nosec G115 -- checked > 0
	if err != nil {
		return Device{}, invalid(op, err.Error())
	}
	msgs, err := b.c.Execute(ctx, op, nl.Message{Header: nl.Header{Type: b.family, Flags: nl.FlagDump}, Data: body})
	if err != nil {
		return Device{}, err
	}
	d, err := decodeDump(msgs, b.family)
	if err != nil {
		return Device{}, &platform.Error{Op: op, Object: "NETLINK_GENERIC", Code: nl.CodeLost, Reason: err.Error()}
	}
	return d, nil
}
