//go:build !router

// Package svc is nmb-adblock.service (brief N-12): the DNS blocker and LAN forwarder of router
// mode, in its own process and user with only CAP_NET_BIND_SERVICE. It listens on port 53 of the
// router-mode LAN address that nmb-netd publishes, and nowhere else; it reads no configuration
// file, holds no netlink socket and runs no program.
package svc

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"nmb/internal/adblock/lists"
)

const (
	stateFormat = "nmb-adblock-state/1"
	nameMagic   = "NMBADB1"
	maxState    = 256 << 10
	maxNameFile = 64 << 20
	maxRules    = 500 // MaxRules
)

// ListState is one enabled list's last download.
type ListState struct {
	ID           string `json:"id"`
	ETag         string `json:"etag,omitempty"`
	LastModified string `json:"last_modified,omitempty"`
	LastOK       int64  `json:"last_ok_ts,omitempty"`
	LastTry      int64  `json:"last_try_ts,omitempty"`
	Result       string `json:"result,omitempty"`
	RefusedUntil int64  `json:"refused_until_ts,omitempty"`
	Names        int    `json:"names"`
	Off          bool   `json:"off,omitempty"` // switched off by the owner: kept and updated, not used (G4c)
}

// State is what survives a restart (the folder is the service's own, 0700).
type State struct {
	Format   string      `json:"format"`
	Blocking bool        `json:"blocking"`
	PausedTo int64       `json:"paused_until_ts,omitempty"`
	Lists    []ListState `json:"lists"`
	Allow    []string    `json:"allow,omitempty"` // the owner's names never blocked (and below them)
	Deny     []string    `json:"deny,omitempty"`  // the owner's names always blocked (and below them)
	Day      string      `json:"day,omitempty"`   // YYYY-MM-DD in the box's zone
	Since    int64       `json:"counted_since_ts,omitempty"`
	Counts   []uint64    `json:"counts,omitempty"`
	// ClientQPS is the owner's rate per client (0: the default; SEC-FLOOD).
	ClientQPS int `json:"client_qps,omitempty"`
	// Records are the owner's local DNS names (package G4a).
	Records []Record `json:"records,omitempty"`
	// AllowRegex and DenyRegex are the owner's patterns (package ADB-LISTS), in the order added.
	AllowRegex []string `json:"allow_regex,omitempty"`
	DenyRegex  []string `json:"deny_regex,omitempty"`
	// QueryLogOff: the owner switched the query log off (it is on by default, as in Python).
	QueryLogOff bool `json:"query_log_off,omitempty"`
}

// Store reads and writes the state folder.
type Store struct{ Dir string }

func (s Store) path(name string) string { return filepath.Join(s.Dir, name) }

// Load reads the state as untrusted input; anything wrong is the default (blocking on, no list).
func (s Store) Load() State {
	b, err := readFile(s.path("state.json"), maxState)
	var st State
	if err != nil || json.Unmarshal(b, &st) != nil || st.Format != stateFormat {
		return State{Format: stateFormat, Blocking: true}
	}
	st.Allow, st.Deny = names(st.Allow), names(st.Deny)
	st.Records = records(st.Records)
	st.AllowRegex, st.DenyRegex = patterns(st.AllowRegex), patterns(st.DenyRegex)
	return st
}

// names keeps the valid, distinct rule names of a loaded state, sorted, at most maxRules.
func names(in []string) []string {
	var out []string
	for _, n := range in {
		if n, ok := lists.RuleName(n); ok && !slices.Contains(out, n) && len(out) < maxRules {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// Save writes the state atomically.
func (s Store) Save(st State) error {
	st.Format = stateFormat
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeAtomic(s.path("state.json"), b)
}

// SaveNames keeps a list's names: "NMBADB1 <sha256 of the body>\n" then one name per line.
func (s Store) SaveNames(id string, names []string) error {
	body := []byte(strings.Join(names, "\n"))
	sum := sha256.Sum256(body)
	return writeAtomic(s.path("list-"+id+".names"), append([]byte(nameMagic+" "+hex.EncodeToString(sum[:])+"\n"), body...))
}

// LoadNames reads a list's names; a changed or broken file is no names.
func (s Store) LoadNames(id string) []string {
	b, err := readFile(s.path("list-"+id+".names"), maxNameFile)
	if err != nil {
		return nil
	}
	head, body, ok := bytes.Cut(b, []byte("\n"))
	sum := sha256.Sum256(body)
	if !ok || string(head) != nameMagic+" "+hex.EncodeToString(sum[:]) || len(body) == 0 {
		return nil
	}
	return strings.Split(string(body), "\n")
}

// DropNames removes a list's file.
func (s Store) DropNames(id string) { _ = os.Remove(s.path("list-" + id + ".names")) }

func readFile(p string, most int64) ([]byte, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- fixed names in the service's own folder
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, most+1))
	if err == nil && int64(len(b)) > most {
		err = errors.New("too large")
	}
	return b, err
}

func writeAtomic(p string, b []byte) error {
	tmp := p + ".tmp"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600) // #nosec G304 -- fixed names in the service's own folder
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, p)
}

// dayOf is the calendar day of t in loc.
func dayOf(t time.Time, loc *time.Location) string { return t.In(loc).Format(time.DateOnly) }
