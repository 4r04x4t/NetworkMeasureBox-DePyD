//go:build !router

package login

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"nmb/internal/web/login/pbkdf2"
)

// The general build's login (package S-01h, brief D1, D2, D10). It wraps the router's *Login and
// reuses its session table, limiter, digest and figures, but none of its file paths: the router
// files of this package are not edited, so the router binary stays byte for byte as it was.
//
// Where the password comes from is decided on every read, in this order (D2):
//
//  1. root's file (/etc/nmb/web-login, nmbd --web-password) exists: it is the password (valid),
//     or there is no login at all (invalid);
//  2. else the daemon's own file (/var/lib/nmbd/web-login, written by sys.credentials): the
//     same;
//  3. else neither exists: the factory default admin/admin, which must be changed.
//
// An invalid file never falls back to the default (fail closed).

// Source is where the login's password comes from now.
type Source string

const (
	SourceDefault Source = "default"
	SourceOwn     Source = "own"
	SourceRoot    Source = "root"
	SourceRefused Source = "refused"
)

// GeneralConfig is everything the general login uses: Config's Path and Owner are root's file
// (/etc/nmb/web-login, root and the daemon's group), OwnPath and OwnOwner the daemon's own file
// in its state folder (/var/lib/nmbd/web-login, the daemon's user and group).
type GeneralConfig struct {
	Config
	OwnPath  string
	OwnOwner Owner
}

// General is the general build's login; NewGeneral makes it.
type General struct {
	l        *Login
	rootPath string
	root     Owner
	ownPath  string
	own      Owner
	iter     int
	changing sync.Mutex // one change at a time (D6, D11)
	hashes   atomic.Int64
	// must marks the slots opened in state default and the digest of each one's token; both
	// are read and written with l.mu held.
	must    [MaxSessions]bool
	mustSum [MaxSessions][pbkdf2.Size]byte
}

// state is one reading of the two files.
type state struct {
	src    Source
	hash   Hash
	sum    [pbkdf2.Size]byte // digest of the source and its content
	reason string            // SourceRefused: the file's reason code
}

// The digest tags of the sources: a change from one source to another, or of a file's content,
// ends every session (D2).
const (
	tagDefault = "default\x00"
	tagOwn     = "own\x00"
	tagRoot    = "root\x00"
)

// NewGeneral checks the configuration.
func NewGeneral(cfg GeneralConfig) (*General, error) {
	if cfg.OwnPath == "" {
		return nil, errors.New("login: the own login file must be named")
	}
	l, err := New(cfg.Config)
	if err != nil {
		return nil, err
	}
	return &General{l: l, rootPath: cfg.Path, root: cfg.Owner, ownPath: cfg.OwnPath, own: cfg.OwnOwner, iter: Iterations}, nil
}

// SetIterations sets the iteration count of a new hash (tests: a smaller count, still within
// the allowed range).
func (g *General) SetIterations(n int) { g.iter = n }

// read decides the source (D2). It reads files and takes no lock.
func (g *General) read() state {
	h, raw, err := ReadFile(g.rootPath, g.root)
	if err == nil {
		return state{src: SourceRoot, hash: h, sum: digestOf(tagRoot, raw)}
	}
	if r := ReasonOf(err); r != ReasonMissing {
		return state{src: SourceRefused, reason: r}
	}
	h, raw, err = ReadFile(g.ownPath, g.own)
	if err == nil {
		return state{src: SourceOwn, hash: h, sum: digestOf(tagOwn, raw)}
	}
	if r := ReasonOf(err); r != ReasonMissing {
		return state{src: SourceRefused, reason: r}
	}
	return state{src: SourceDefault, sum: digestOf(tagDefault, nil)}
}

func digestOf(tag string, raw []byte) [pbkdf2.Size]byte {
	return pbkdf2.Sum256(append([]byte(tag), raw...))
}

// note records a state that was read: another digest than the last one ends every session; a
// refused state ends them all and forgets the digest. Called with l.mu held.
func (g *General) note(st state, now time.Duration) {
	l := g.l
	if st.src == SourceRefused {
		g.clearAll()
		l.seenSet, l.checked, l.checkedAt = false, true, now
		return
	}
	if l.seenSet && st.sum != l.seen {
		g.clearAll()
	}
	l.seen, l.seenSet, l.checked, l.checkedAt = st.sum, true, true, now
}

// clearAll ends every session. Called with l.mu held.
func (g *General) clearAll() {
	g.l.sessions.clearAll()
	g.must = [MaxSessions]bool{}
}

// recheckGeneral reads the files again at most every recheckEvery (D10). Called with l.mu held.
func (g *General) recheckGeneral(now time.Duration) {
	if g.l.checked && now-g.l.checkedAt < recheckEvery {
		return
	}
	g.note(g.read(), now)
}

// Source is where the password comes from now (also recorded, as a login try would).
func (g *General) Source() Source {
	st := g.read()
	g.l.mu.Lock()
	g.note(st, g.l.now())
	g.l.mu.Unlock()
	return st.src
}

// Ready is true in the states default, own and root (D12): only a refused file closes the login.
func (g *General) Ready() bool { return g.FileReason() == "" }

// FileReason is the refused file's reason code, "" in every other state (D12).
func (g *General) FileReason() string {
	st := g.read()
	g.l.mu.Lock()
	g.note(st, g.l.now())
	g.l.mu.Unlock()
	return st.reason
}

// ReadSource is the state of the two files without a login (nmbd --status of the general build,
// D5c): the source and, when refused, the file's reason code.
func ReadSource(rootPath string, root Owner, ownPath string, own Owner) (Source, string) {
	st := (&General{rootPath: rootPath, root: root, ownPath: ownPath, own: own}).read()
	return st.src, st.reason
}

// Hashes is how many password hashes the login computed (the tests' timing seam, D4).
func (g *General) Hashes() int64 { return g.hashes.Load() }
