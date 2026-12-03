package nft

import (
	"io"
	"os"
	"strings"

	"nmb/platform"
)

// The forwarding keys (brief N-02 5.4). Only the firewall writes them (N02-R04); they are not
// in N-01's tuning allow-list.
const (
	FwdIPv4 = "net/ipv4/ip_forward"
	FwdIPv6 = "net/ipv6/conf/all/forwarding"
)

// Forwarding reads and writes the two keys under a /proc/sys root (tests give a fixture).
type Forwarding struct{ root *os.Root }

// OpenForwarding opens dir ("/proc/sys").
func OpenForwarding(dir string) (*Forwarding, error) {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Forwarding{root: r}, nil
}

// Close closes the root.
func (f *Forwarding) Close() error { return f.root.Close() }

func check(key string) error {
	if key != FwdIPv4 && key != FwdIPv6 {
		return &platform.Error{Op: "forwarding", Object: key, Code: "invalid", Reason: "not a forwarding key"}
	}
	return nil
}

// Get is the key's value (true when "1").
func (f *Forwarding) Get(key string) (bool, error) {
	if err := check(key); err != nil {
		return false, err
	}
	fh, err := f.root.Open(key)
	if err != nil {
		return false, err
	}
	defer func() { _ = fh.Close() }()
	b, err := io.ReadAll(io.LimitReader(fh, 16))
	return strings.TrimSpace(string(b)) == "1", err
}

// Set writes the key when it differs.
func (f *Forwarding) Set(key string, on bool) error {
	cur, err := f.Get(key)
	if err != nil || cur == on {
		return err
	}
	v := "0\n"
	if on {
		v = "1\n"
	}
	fh, err := f.root.OpenFile(key, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return err
	}
	_, err = fh.WriteString(v)
	if cerr := fh.Close(); err == nil {
		err = cerr
	}
	return err
}
