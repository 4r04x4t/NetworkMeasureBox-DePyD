package netx

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Sources are the machine files netx reads. The product takes SystemSources; a test hands in
// files of its own (brief F-06 5.8: no test reads the host's /proc or /sys).
type Sources struct {
	Route      string // the IPv4 routing table (/proc/net/route)
	Route6     string // the IPv6 routing table (/proc/net/ipv6_route)
	ClassNet   string // the folder of the links (/sys/class/net)
	ResolvConf string // the resolver's file (/etc/resolv.conf)
	ProcNet    string // the process's socket tables (/proc/self/net)
}

// SystemSources are the kernel's and the system's files.
func SystemSources() Sources {
	return Sources{Route: "/proc/net/route", Route6: "/proc/net/ipv6_route", ClassNet: "/sys/class/net",
		ResolvConf: "/etc/resolv.conf", ProcNet: "/proc/self/net"}
}

// errTooLarge marks a file over its read limit.
var errTooLarge = errors.New("netx: file over its read limit")

// readLimited reads at most limit bytes of the file at path; a longer file is an error. The file
// is opened read-only; /proc and /sys files report size 0, so the limit is applied while reading.
func readLimited(path string, limit int64) ([]byte, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: %d bytes", errTooLarge, limit)
	}
	return data, nil
}
