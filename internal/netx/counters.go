package netx

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strconv"
)

// counterFileLimit bounds one statistics file (a decimal uint64 and a newline).
const counterFileLimit = 32

// Counters are a link's byte counters since the link came up (the kernel's rtnl_link_stats64).
type Counters struct {
	RxBytes, TxBytes uint64
}

// LinkCounters reads rx_bytes and tx_bytes of link from src.ClassNet/<link>/statistics. A missing,
// unreadable or malformed file is an error; a value is never made up.
func LinkCounters(src Sources, link string) (Counters, error) {
	if err := checkLink(link); err != nil {
		return Counters{}, err
	}
	dir := filepath.Join(src.ClassNet, link, "statistics")
	rx, err := readCounter(filepath.Join(dir, "rx_bytes"))
	if err != nil {
		return Counters{}, err
	}
	tx, err := readCounter(filepath.Join(dir, "tx_bytes"))
	if err != nil {
		return Counters{}, err
	}
	return Counters{RxBytes: rx, TxBytes: tx}, nil
}

func readCounter(path string) (uint64, error) {
	data, err := readLimited(path, counterFileLimit)
	if err != nil {
		return 0, fmt.Errorf("netx: counter %s: %w", filepath.Base(path), err)
	}
	return ParseCounter(data)
}

// ParseCounter reads one statistics file: ASCII digits and one final newline, nothing else.
func ParseCounter(data []byte) (uint64, error) {
	text, ok := bytes.CutSuffix(data, []byte("\n"))
	if !ok || len(text) == 0 || len(text) > 20 {
		return 0, fmt.Errorf("netx: counter %q is not one decimal line", data)
	}
	for _, c := range text {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("netx: counter %q is not one decimal line", data)
		}
	}
	n, err := strconv.ParseUint(string(text), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("netx: counter: %w", err)
	}
	return n, nil
}
