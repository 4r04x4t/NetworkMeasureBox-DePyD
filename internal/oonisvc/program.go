//go:build !router

package oonisvc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"nmb/internal/ooni"
)

// Program is the pinned program in the service's home: its state, one fetch at a time.
type Program struct {
	Dir   string
	Asset ooni.Asset
	Get   ooni.Getter
	Logf  func(code string)

	mu       sync.Mutex
	fetching bool
	failure  string
}

func (p *Program) path() string { return filepath.Join(p.Dir, ooni.ProgramName) }

// State is the program's state and the last fetch's failure code.
func (p *Program) State() (string, string) {
	p.mu.Lock()
	fetching, failure := p.fetching, p.failure
	p.mu.Unlock()
	if fetching {
		return ProgramFetching, ""
	}
	err := ooni.Verify(p.path(), p.Asset)
	switch {
	case err == nil:
		return ProgramReady, ""
	case errors.Is(err, os.ErrNotExist):
		return ProgramAbsent, failure
	}
	return ProgramBad, failure
}

// Prepare starts the fetch in the background; false: one is running already.
func (p *Program) Prepare(ctx context.Context) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fetching {
		return false
	}
	p.fetching, p.failure = true, ""
	go p.fetch(ctx)
	return true
}

func (p *Program) fetch(ctx context.Context) {
	err := ooni.Fetch(ctx, p.Get, p.Dir, p.Asset)
	code := "ooni_svc_fetch_ok"
	p.mu.Lock()
	switch {
	case errors.Is(err, ooni.ErrHash):
		p.failure, code = "hash", "ooni_svc_fetch_hash"
	case err != nil:
		p.failure, code = "download", "ooni_svc_fetch_failed"
	}
	p.fetching = false
	p.mu.Unlock()
	p.Logf(code)
}

// Remove deletes the program; false: a fetch is running (asked again later).
func (p *Program) Remove() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fetching {
		return false
	}
	err := os.Remove(p.path())
	p.failure = ""
	return err == nil || errors.Is(err, os.ErrNotExist)
}
