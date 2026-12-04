//go:build !router

package fulld

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"sync"

	"nmb/internal/report/sign"
	"nmb/internal/statefile"
)

// The box's export key (brief R-03 4.13, B4): an Ed25519 seed in the daemon's state folder
// (user nmbd, mode 0600), made by the daemon the first time a report is signed. It is never
// exported, sent, logged or printed; only its public key and fingerprint leave the daemon.

const exportKeyFile = "report-sign.key"

// exportKey loads or makes the key once; a failure is tried again at the next report.
type exportKey struct {
	open func() (*statefile.Dir, error)
	rule statefile.FileRule
	rand io.Reader
	mu   sync.Mutex
	s    *sign.Signer
}

func (p Places) exportKey() *exportKey {
	r := p.fileRule()
	r.MaxBytes = ed25519.SeedSize
	return &exportKey{open: p.openState, rule: r, rand: rand.Reader}
}

// Signer is the box's signer; an error leaves the report unsigned (its footer says so).
func (k *exportKey) Signer() (*sign.Signer, error) {
	if k == nil {
		return nil, errors.New("fulld: no export key")
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.s != nil {
		return k.s, nil
	}
	dir, err := k.open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	seed, err := dir.Read(exportKeyFile, k.rule)
	if statefile.ReasonOf(err) == statefile.ReasonMissing {
		seed = make([]byte, ed25519.SeedSize)
		if _, err = io.ReadFull(k.rand, seed); err != nil {
			return nil, err
		}
		err = dir.WriteAtomic(exportKeyFile, seed, k.rule)
	}
	if err != nil {
		return nil, err
	}
	if k.s, err = sign.NewSigner(seed); err != nil {
		return nil, err
	}
	return k.s, nil
}
