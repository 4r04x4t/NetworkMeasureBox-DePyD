package dhcpd

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"syscall"
	"time"
)

const (
	leaseFormat  = "nmb-netd-leases/1"
	maxLeaseFile = 512 << 10
)

// LeaseFile keeps the leases across a restart of nmb-netd (KF-0206: a client renewing after a
// restart gets its address), in netd's own state folder.
type LeaseFile struct{ Path string }

type leaseRow struct {
	MAC     string `json:"mac"`
	IP      string `json:"ip"`
	Expires int64  `json:"expires_ts"` // 0: infinite
	Host    string `json:"host,omitempty"`
}

type leaseDoc struct {
	Format string     `json:"format"`
	Leases []leaseRow `json:"leases"`
}

// Load reads the file as untrusted input; anything wrong is no leases.
func (f *LeaseFile) Load() []Lease {
	fd, err := os.OpenFile(f.Path, os.O_RDONLY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- netd's own state folder
	if err != nil {
		return nil
	}
	defer func() { _ = fd.Close() }()
	b, err := io.ReadAll(io.LimitReader(fd, maxLeaseFile+1))
	var d leaseDoc
	if err != nil || len(b) > maxLeaseFile || json.Unmarshal(b, &d) != nil || d.Format != leaseFormat {
		return nil
	}
	var out []Lease
	for _, r := range d.Leases {
		if l, err := r.lease(); err == nil && len(out) < MaxLeases {
			out = append(out, l)
		}
	}
	return out
}

func (r leaseRow) lease() (Lease, error) {
	hw, err := net.ParseMAC(r.MAC)
	ip, perr := netip.ParseAddr(r.IP)
	if err != nil || perr != nil || len(hw) != 6 || !ip.Is4() || r.Expires < 0 {
		return Lease{}, errors.New("bad lease row")
	}
	l := Lease{MAC: [6]byte(hw), IP: ip, Host: cleanHost([]byte(r.Host))}
	if r.Expires > 0 {
		l.Expires = time.Unix(r.Expires, 0)
	}
	return l, nil
}

// Save writes the leases atomically (0600).
func (f *LeaseFile) Save(ls []Lease) {
	d := leaseDoc{Format: leaseFormat, Leases: make([]leaseRow, 0, len(ls))}
	for _, l := range ls {
		r := leaseRow{MAC: net.HardwareAddr(l.MAC[:]).String(), IP: l.IP.String(), Host: l.Host}
		if !l.Expires.IsZero() {
			r.Expires = l.Expires.Unix()
		}
		d.Leases = append(d.Leases, r)
	}
	b, err := json.Marshal(d)
	if err != nil {
		return
	}
	tmp := f.Path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, f.Path)
	}
}
