package dhcpc

import (
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"time"
)

// maxStoreBytes caps the stored lease file; a bigger file is not read.
const maxStoreBytes = 4096

// FileStore keeps one link's lease in a root-owned 0600 JSON file (written to a temporary file
// in the same folder, then renamed). A file of another link or MAC, a bad or oversized file is
// ignored and removed on Clear.
type FileStore struct {
	Path string
	Link string
	MAC  [6]byte
}

type storedLease struct {
	Link   string        `json:"link"`
	MAC    string        `json:"mac"`
	Addr   netip.Prefix  `json:"addr"`
	Router netip.Addr    `json:"router"`
	DNS    []netip.Addr  `json:"dns,omitempty"`
	Server netip.Addr    `json:"server"`
	Time   time.Duration `json:"time"`
	T1     time.Duration `json:"t1"`
	T2     time.Duration `json:"t2"`
	Ends   time.Time     `json:"ends"`
}

func (f FileStore) mac() string { return net.HardwareAddr(f.MAC[:]).String() }

// Load gives the stored lease when it belongs to this link and MAC and is well formed.
func (f FileStore) Load() (Lease, time.Time, bool) {
	fi, err := os.Lstat(f.Path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxStoreBytes {
		return Lease{}, time.Time{}, false
	}
	b, err := os.ReadFile(f.Path)
	var s storedLease
	if err != nil || json.Unmarshal(b, &s) != nil || s.Link != f.Link || s.MAC != f.mac() {
		return Lease{}, time.Time{}, false
	}
	if !s.Addr.Addr().Is4() || s.Addr.Bits() < 1 || s.Addr.Bits() > 32 || s.Time < 0 || s.T1 < 0 || s.T2 < s.T1 || len(s.DNS) > 8 {
		return Lease{}, time.Time{}, false
	}
	return Lease{Addr: s.Addr, Router: s.Router, DNS: s.DNS, Server: s.Server, Time: s.Time, T1: s.T1, T2: s.T2}, s.Ends, true
}

// Save writes the lease; an error is dropped (the next bind writes again).
func (f FileStore) Save(l Lease, ends time.Time) {
	b, err := json.Marshal(storedLease{Link: f.Link, MAC: f.mac(), Addr: l.Addr, Router: l.Router, DNS: l.DNS,
		Server: l.Server, Time: l.Time, T1: l.T1, T2: l.T2, Ends: ends.UTC()})
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(f.Path), ".wan_lease-*")
	if err != nil {
		return
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, werr := tmp.Write(b)
	serr := tmp.Sync()
	if cerr := tmp.Close(); errors.Join(werr, serr, cerr) == nil {
		_ = os.Rename(tmp.Name(), f.Path)
	}
}

// Clear removes the stored lease.
func (f FileStore) Clear() { _ = os.Remove(f.Path) }
