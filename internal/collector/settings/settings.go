//go:build !router

// Package settings is the collector's collector.json (brief S-13 6.2): the admin password hash
// and the device keys (tokens) as SHA-256 digests, in the Python server's format so that a
// Python collector's folder opens here and the Python server can open this one again. Native
// additions are members the Python server keeps and ignores: tokens.<name>.max_boxes,
// tokens.<name>.revoked (a tombstone without a digest), tls_cert and tls_key. Unknown members
// are kept on every rewrite.
package settings

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
)

// FileName is the settings file inside the data folder.
const FileName = "collector.json"

// Limits of the file and its values.
const (
	MaxFileBytes = 1 << 20 // a larger file is refused, not read
	MaxTokenLen  = 200     // a bearer value longer than this is no token (brief 4.2)
	MaxNameLen   = 64
	MaxBoxesMax  = 100_000
	digestLen    = 64
)

// Errors name the member, never the value.
var (
	ErrFile     = errors.New("settings: collector.json is not valid")
	ErrName     = errors.New("settings: a token name is 1 to 64 of A-Z a-z 0-9 . _ -")
	ErrExists   = errors.New("settings: that token name exists or existed")
	ErrUnknown  = errors.New("settings: no current token of that name")
	ErrMaxBoxes = errors.New("settings: max boxes is 1 to 100000")
)

// Token is one device key. Digest is "" for a revoked one. MaxBoxes 0 means no limit (a token
// the Python server made); a native token holds one box unless said otherwise.
type Token struct {
	Name     string
	Digest   string
	Created  int64
	MaxBoxes int64
	Revoked  bool
}

// Snapshot is one parsed file. It is never changed after it is made: writers make a new one.
type Snapshot struct {
	AdminPassword string
	Tokens        []Token // sorted by name
	TLSCert       string
	TLSKey        string

	top  map[string]json.RawMessage
	toks map[string]map[string]json.RawMessage
}

// Empty is the snapshot of a folder without a file.
func Empty() *Snapshot {
	return &Snapshot{top: map[string]json.RawMessage{}, toks: map[string]map[string]json.RawMessage{}}
}

// Parse reads a file's bytes strictly: every known member has its type, digests are 64 lowercase
// hex characters.
func Parse(data []byte) (*Snapshot, error) {
	if len(data) > MaxFileBytes {
		return nil, ErrFile
	}
	s := Empty()
	if err := json.Unmarshal(data, &s.top); err != nil || s.top == nil {
		return nil, ErrFile
	}
	if err := s.parseTop(); err != nil {
		return nil, err
	}
	return s, s.parseTokens()
}

func (s *Snapshot) parseTop() error {
	for key, dst := range map[string]*string{"admin_password": &s.AdminPassword, "tls_cert": &s.TLSCert, "tls_key": &s.TLSKey} {
		if raw, ok := s.top[key]; ok && json.Unmarshal(raw, dst) != nil {
			return fmt.Errorf("%w: member %s", ErrFile, key)
		}
	}
	return nil
}

func (s *Snapshot) parseTokens() error {
	raw, ok := s.top["tokens"]
	if !ok {
		return nil
	}
	if err := json.Unmarshal(raw, &s.toks); err != nil || s.toks == nil {
		return fmt.Errorf("%w: member tokens", ErrFile)
	}
	for name, m := range s.toks {
		t, err := tokenOf(name, m)
		if err != nil {
			return err
		}
		s.Tokens = append(s.Tokens, t)
	}
	sort.Slice(s.Tokens, func(i, j int) bool { return s.Tokens[i].Name < s.Tokens[j].Name })
	return nil
}

func tokenOf(name string, m map[string]json.RawMessage) (Token, error) {
	t := Token{Name: name}
	bad := fmt.Errorf("%w: a token entry", ErrFile)
	if m == nil || unmarshalIf(m, "digest", &t.Digest) != nil || unmarshalIf(m, "created", &t.Created) != nil ||
		unmarshalIf(m, "max_boxes", &t.MaxBoxes) != nil || unmarshalIf(m, "revoked", &t.Revoked) != nil {
		return t, bad
	}
	if t.MaxBoxes < 0 || t.MaxBoxes > MaxBoxesMax {
		return t, bad
	}
	if t.Revoked {
		t.Digest = ""
		return t, nil
	}
	if !validDigest(t.Digest) {
		return t, bad
	}
	return t, nil
}

func unmarshalIf(m map[string]json.RawMessage, key string, dst any) error {
	raw, ok := m[key]
	if !ok {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func validDigest(d string) bool {
	if len(d) != digestLen {
		return false
	}
	for i := 0; i < len(d); i++ {
		if !(d[i] >= '0' && d[i] <= '9' || d[i] >= 'a' && d[i] <= 'f') {
			return false
		}
	}
	return true
}

// Digest is the token's SHA-256 in lowercase hex, as the Python server stores it.
func Digest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// ValidBearer says whether a bearer value may be a token at all: 1 to MaxTokenLen bytes of
// printable ASCII. Anything else is refused without being hashed.
func ValidBearer(v string) bool {
	if v == "" || len(v) > MaxTokenLen {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x21 || v[i] > 0x7e {
			return false
		}
	}
	return true
}

// Lookup finds the current token whose digest is the bearer value's. Every current digest is
// compared in constant time, so the answer's time does not say which entry matched.
func (s *Snapshot) Lookup(bearer string) (Token, bool) {
	if !ValidBearer(bearer) {
		return Token{}, false
	}
	want := []byte(Digest(bearer))
	found, hit := Token{}, 0
	for _, t := range s.Tokens {
		if t.Revoked {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(t.Digest), want) == 1 {
			found, hit = t, 1
		}
	}
	return found, hit == 1
}

// Token gives the entry of a name, revoked or not.
func (s *Snapshot) Token(name string) (Token, bool) {
	for _, t := range s.Tokens {
		if t.Name == name {
			return t, true
		}
	}
	return Token{}, false
}

// Marshal writes the file: the known members over the kept ones, two-space indent as Python.
func (s *Snapshot) Marshal() ([]byte, error) {
	top := make(map[string]json.RawMessage, len(s.top)+3)
	for k, v := range s.top {
		top[k] = v
	}
	put := func(k string, v any) { b, _ := json.Marshal(v); top[k] = b }
	put("admin_password", s.AdminPassword)
	setOrDrop(top, "tls_cert", s.TLSCert)
	setOrDrop(top, "tls_key", s.TLSKey)
	toks := make(map[string]map[string]json.RawMessage, len(s.Tokens))
	for _, t := range s.Tokens {
		toks[t.Name] = tokenMembers(s.toks[t.Name], t)
	}
	put("tokens", toks)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(top); err != nil {
		return nil, fmt.Errorf("settings: encode: %w", err)
	}
	return buf.Bytes(), nil
}

func setOrDrop(top map[string]json.RawMessage, k, v string) {
	if v == "" {
		delete(top, k)
		return
	}
	b, _ := json.Marshal(v)
	top[k] = b
}

func tokenMembers(kept map[string]json.RawMessage, t Token) map[string]json.RawMessage {
	m := make(map[string]json.RawMessage, len(kept)+4)
	for k, v := range kept {
		m[k] = v
	}
	put := func(k string, v any) { b, _ := json.Marshal(v); m[k] = b }
	put("created", t.Created)
	if t.Revoked {
		delete(m, "digest")
		put("revoked", true)
	} else {
		put("digest", t.Digest)
		delete(m, "revoked")
	}
	if t.MaxBoxes > 0 {
		put("max_boxes", t.MaxBoxes)
	}
	return m
}
