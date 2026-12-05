package login

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"

	"nmb/internal/web/login/pbkdf2"
)

// The login file (brief S-01r D1, D3): one line "pbkdf2-sha256$<iterations>$<salt>$<key>", salt
// and key in standard base64 without padding, an optional end of line. It is owned by root,
// group nmb, mode 0640: the daemon (user nmb in ujail) reads it and cannot change it.

const (
	scheme = "pbkdf2-sha256"
	// Iterations is the count a new hash gets (D1: about 0.6 s on the 24Kc, an estimate).
	Iterations    = 40000
	minIterations = 10000
	maxIterations = 1000000
	saltLen       = 16
	keyLen        = 32
	// MaxFileSize bounds the file; a larger one is a bad file.
	MaxFileSize = 256
	// MinPassword and MaxPassword bound the password in bytes.
	MinPassword = 10
	MaxPassword = 128
)

// Reasons a login file is not taken: codes only, never a byte of the file.
const (
	ReasonMissing = "missing"
	ReasonOwner   = "owner"
	ReasonMode    = "mode"
	ReasonSize    = "size"
	ReasonFormat  = "format"
	ReasonRead    = "read"
)

// FileError is a refused login file; Reason is one of the codes above.
type FileError struct{ Reason string }

func (e *FileError) Error() string { return "login file refused: " + e.Reason }

func refused(reason string) error { return &FileError{Reason: reason} }

// ReasonOf is the code of a refused file ("" for nil, ReasonRead for any other error).
func ReasonOf(err error) string {
	var fe *FileError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &fe):
		return fe.Reason
	}
	return ReasonRead
}

// Hash is one parsed hash line.
type Hash struct {
	Iter int
	Salt []byte
	Key  []byte
}

// ParseHash reads a hash line (the whole file's content).
func ParseHash(b []byte) (Hash, error) {
	line := bytes.TrimSuffix(b, []byte("\n"))
	// the base64 decoder skips CR and LF inside its input: they are refused here (fuzz finding)
	if bytes.ContainsAny(line, "\r\n") {
		return Hash{}, refused(ReasonFormat)
	}
	parts := strings.Split(string(line), "$")
	if len(parts) != 4 || parts[0] != scheme {
		return Hash{}, refused(ReasonFormat)
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < minIterations || iter > maxIterations || parts[1] != strconv.Itoa(iter) {
		return Hash{}, refused(ReasonFormat)
	}
	enc := base64.RawStdEncoding.Strict()
	salt, err1 := enc.DecodeString(parts[2])
	key, err2 := enc.DecodeString(parts[3])
	if err1 != nil || err2 != nil || len(salt) != saltLen || len(key) != keyLen {
		return Hash{}, refused(ReasonFormat)
	}
	return Hash{Iter: iter, Salt: salt, Key: key}, nil
}

// Format is the file's line for h.
func (h Hash) Format() []byte {
	enc := base64.RawStdEncoding
	return []byte(scheme + "$" + strconv.Itoa(h.Iter) + "$" + enc.EncodeToString(h.Salt) + "$" + enc.EncodeToString(h.Key) + "\n")
}

// Verify reports whether password gives the hash's key (compared in constant shape).
func (h Hash) Verify(password []byte) bool {
	got := pbkdf2.Key(password, h.Salt, h.Iter, len(h.Key))
	ok := pbkdf2.Equal(got, h.Key)
	clear(got)
	return ok
}

// NewHash hashes password with a fresh salt from random and the given iteration count.
func NewHash(password []byte, iter int, random func([]byte) error) (Hash, error) {
	if len(password) < MinPassword || len(password) > MaxPassword {
		return Hash{}, errors.New("login: password length out of range")
	}
	if iter < minIterations || iter > maxIterations {
		return Hash{}, errors.New("login: iteration count out of range")
	}
	salt := make([]byte, saltLen)
	if err := random(salt); err != nil {
		return Hash{}, fmt.Errorf("login: salt: %w", err)
	}
	return Hash{Iter: iter, Salt: salt, Key: pbkdf2.Key(password, salt, iter, keyLen)}, nil
}

// Owner is who must own the file: user, group, and the permission bits that may be set.
type Owner struct {
	UID, GID int
}

// allowedPerm: read and write for the owner, read for the group, nothing for others.
const allowedPerm = 0o640

// ReadFile opens path without following a link and takes its content only when it is a regular
// file of o, with no permission bit beyond 0640, at most MaxFileSize bytes and a valid hash.
func ReadFile(path string, o Owner) (Hash, []byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) // #nosec G304 -- the login file the profile names, no link followed, owner and mode checked
	if errors.Is(err, os.ErrNotExist) {
		return Hash{}, nil, refused(ReasonMissing)
	}
	if err != nil {
		return Hash{}, nil, refused(ReasonRead)
	}
	defer func() { _ = f.Close() }()
	var st syscall.Stat_t
	if err := syscall.Fstat(int(f.Fd()), &st); err != nil {
		return Hash{}, nil, refused(ReasonRead)
	}
	if err := checkStat(st, o); err != nil {
		return Hash{}, nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, MaxFileSize+1))
	if err != nil {
		return Hash{}, nil, refused(ReasonRead)
	}
	if len(raw) > MaxFileSize {
		return Hash{}, nil, refused(ReasonSize)
	}
	h, err := ParseHash(raw)
	return h, raw, err
}

func checkStat(st syscall.Stat_t, o Owner) error {
	switch {
	case st.Mode&syscall.S_IFMT != syscall.S_IFREG:
		return refused(ReasonMode)
	case int(st.Uid) != o.UID || int(st.Gid) != o.GID:
		return refused(ReasonOwner)
	case st.Mode&0o7777&^allowedPerm != 0:
		return refused(ReasonMode)
	case st.Size > MaxFileSize:
		return refused(ReasonSize)
	}
	return nil
}
