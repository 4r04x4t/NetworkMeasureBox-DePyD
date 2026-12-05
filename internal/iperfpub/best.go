//go:build !router

package iperfpub

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// The "best server" switch of the iPerf3 schedule: a file in nmbd's state folder that holds
// "on" when the owner turned it on. Missing or anything else is off.
const (
	switchOn    = "on\n"
	maxSwitch   = 16
	switchPerms = 0o600
)

// ErrNoList is a picker without a list.
var ErrNoList = errors.New("iperfpub: no server list")

// Picker is the schedule's best-server source: the switch, the list and the prober. The last
// probe's results are kept in memory for the page.
type Picker struct {
	Path   string // the switch file
	List   []Server
	Prober Prober

	mu   sync.Mutex
	last []Result
}

// On reports whether the owner turned the option on.
func (p *Picker) On() bool {
	f, err := os.Open(p.Path)
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, maxSwitch)
	n, _ := f.Read(b)
	return string(b[:n]) == switchOn
}

// Set turns the option on or off (written whole, then renamed into place).
func (p *Picker) Set(on bool) error {
	if !on {
		if err := os.Remove(p.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(p.Path), ".iperf-best-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(switchPerms); err != nil {
		_ = tmp.Close() // the write error is the one returned
		return err
	}
	if _, err := tmp.WriteString(switchOn); err != nil {
		_ = tmp.Close() // the write error is the one returned
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p.Path)
}

// ProbeAll probes the whole list now and keeps the results.
func (p *Picker) ProbeAll(ctx context.Context) ([]Result, error) {
	if len(p.List) == 0 {
		return nil, ErrNoList
	}
	rs := p.Prober.Probe(ctx, p.List)
	p.mu.Lock()
	p.last = rs
	p.mu.Unlock()
	return rs, nil
}

// Last are the results of the last probe (nil before the first).
func (p *Picker) Last() []Result {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Result(nil), p.last...)
}

// Pick is the server a scheduled iPerf3 job starts with: only while the option is on, after a
// fresh probe; false when it is off or no server answered.
func (p *Picker) Pick(ctx context.Context) (host string, port uint16, ok bool) {
	if !p.On() {
		return "", 0, false
	}
	rs, err := p.ProbeAll(ctx)
	if err != nil {
		return "", 0, false
	}
	b, ok := Best(rs)
	return b.Host, b.Port, ok
}
