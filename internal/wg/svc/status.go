//go:build !router

package svc

import (
	"context"
	"slices"
	"time"

	"nmb/internal/wg/register"
	"nmb/platform/linux/wgnl"
)

// onlineWithin is the handshake age under which a peer is online (WireGuard's reject time).
const onlineWithin = 180 * time.Second

// PeerStatus is one peer (brief N-13 4.5); null where it is not known, never 0.
type PeerStatus struct {
	Name      string  `json:"name"`
	IPv4      string  `json:"ipv4"`
	IPv6      string  `json:"ipv6,omitempty"`
	PublicKey string  `json:"public_key"`
	Created   int64   `json:"created_ts"`
	State     string  `json:"state"`
	Endpoint  *string `json:"endpoint"`
	Handshake *int64  `json:"latest_handshake_ts"`
	AgeS      *int64  `json:"handshake_age_s"`
	Online    *bool   `json:"online"`
	Rx        *uint64 `json:"rx_bytes"`
	Tx        *uint64 `json:"tx_bytes"`
	stamped   bool    // the kernel has a handshake stamp (shown or not)
}

// Status is the server's status.
type Status struct {
	Supported   bool         `json:"supported"`
	Reason      string       `json:"reason,omitempty"`
	Enabled     bool         `json:"enabled"`
	State       string       `json:"state"` // off, running, failed
	Code        string       `json:"code,omitempty"`
	Mismatch    string       `json:"mismatch,omitempty"` // running_while_off
	Link        *string      `json:"link"`
	ListenPort  *uint16      `json:"listen_port"`
	ServerKey   *string      `json:"server_public_key"`
	Port        uint16       `json:"port"`
	Subnet4     string       `json:"subnet"`
	Subnet6     string       `json:"subnet_ipv6"`
	DNS         []string     `json:"dns"`
	Endpoint    string       `json:"public_endpoint"`
	ClockSynced bool         `json:"clock_synced"`
	Register    string       `json:"register"` // ok, invalid
	Total       int          `json:"peers_total"`
	Online      *int         `json:"peers_online"`
	Peers       []PeerStatus `json:"peers"`
	Forwarding  Forwarding   `json:"forwarding"`
}

// Status reads the kernel each time (never from the setting: N13-R1) and never makes a key.
func (s *Service) Status(ctx context.Context) Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	set := s.Store.Settings()
	st := Status{Supported: s.Kernel != nil, Reason: s.Reason, Enabled: set.Enabled, State: "off", Port: set.Port,
		Subnet4: set.Subnet4.String(), Endpoint: set.PublicEndpoint, Register: "ok", Peers: []PeerStatus{}, DNS: []string{},
		Forwarding: s.fwd}
	if st.Forwarding.State == "" {
		st.Forwarding.State = "off"
	}
	if set.Subnet6.IsValid() {
		st.Subnet6 = set.Subnet6.String()
	}
	for _, a := range set.DNS {
		st.DNS = append(st.DNS, a.String())
	}
	st.ClockSynced = s.Synced != nil && s.Synced()
	if k, ok, err := s.Store.ServerKey(); err == nil && ok {
		v := k.Public().Reveal()
		st.ServerKey = &v
	}
	peers, err := s.Store.Peers()
	if err != nil {
		st.Register = "invalid"
	}
	st.Total = len(peers)
	dev, running := s.device(ctx)
	s.stateOf(&st, set, running, dev)
	for _, p := range peers {
		st.Peers = append(st.Peers, s.peerStatus(p, dev, running, st.ClockSynced))
	}
	if running {
		st.Online = countOnline(st.Peers)
	}
	return st
}

func (s *Service) device(ctx context.Context) (wgnl.Device, bool) {
	if s.Kernel == nil {
		return wgnl.Device{}, false
	}
	c, cancel := s.call(ctx)
	defer cancel()
	idx, err := s.Kernel.Find(c)
	if err != nil || idx == 0 {
		return wgnl.Device{}, false
	}
	d, err := s.Kernel.Device(c, idx)
	return d, err == nil && !d.PublicKey.IsZero() && d.ListenPort != 0
}

func (s *Service) stateOf(st *Status, set Settings, running bool, d wgnl.Device) {
	switch {
	case running:
		st.State = "running"
		name, port := LinkName, d.ListenPort
		st.Link, st.ListenPort = &name, &port
		if !set.Enabled {
			st.Mismatch = "running_while_off"
		}
	case s.failed != "":
		st.State, st.Code = "failed", s.failed
	}
}

func (s *Service) peerStatus(p register.Peer, d wgnl.Device, running, synced bool) PeerStatus {
	ps := PeerStatus{Name: p.Name, IPv4: p.IPv4.String(), PublicKey: p.PublicKey.Reveal(), Created: p.Created, State: p.State}
	if p.IPv6.IsValid() {
		ps.IPv6 = p.IPv6.String()
	}
	i := slices.IndexFunc(d.Peers, func(k wgnl.Peer) bool { return k.PublicKey == p.PublicKey })
	if !running || i < 0 {
		return ps
	}
	k := d.Peers[i]
	rx, tx := k.RxBytes, k.TxBytes
	ps.Rx, ps.Tx = &rx, &tx
	if k.Endpoint.IsValid() {
		e := k.Endpoint.String()
		ps.Endpoint = &e
	}
	ps.stamped = k.Handshake != 0
	s.handshake(&ps, k.Handshake, synced)
	return ps
}

// handshake fills the three time fields only from a stamp a synchronised wall clock can judge.
func (s *Service) handshake(ps *PeerStatus, ms int64, synced bool) {
	now := s.now().UnixMilli()
	if ms == 0 || !synced || ms > now {
		return
	}
	age := (now - ms) / 1000
	on := time.Duration(now-ms)*time.Millisecond < onlineWithin
	ps.Handshake, ps.AgeS, ps.Online = &ms, &age, &on
}

func countOnline(peers []PeerStatus) *int {
	n := 0
	for _, p := range peers {
		if p.Online == nil && p.stamped {
			return nil // a handshake whose time cannot be judged
		}
		if p.Online != nil && *p.Online {
			n++
		}
	}
	return &n
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return s.Clock.Wall()
}
