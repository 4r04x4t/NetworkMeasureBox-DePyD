// Package sysop is nmbd's side of the router's system operations helper (package RTUI2,
// /usr/libexec/nmb-sysop): the firmware update and the factory reset of the web page. nmbd runs
// as user nmb in ujail and can do neither, so it writes a request into the helper's folder,
// wakes the helper through the folder's FIFO and reads the helper's answer, a file it takes only
// as root's own (regular, one link, uid 0, at most AnswerMax bytes). The image itself is never
// held here: Upload copies the request body into the helper's FIFO as it comes, in small
// pieces, so nmbd's memory does not grow with the image.
package sysop

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"nmb/internal/statefile/kernrand"
)

// Limits of the helper (nmb-sysop SIZEMAX, ASKMAX) and of the answer.
const (
	// MaxImage is the largest image: the WR1043ND v1's firmware partition (7,936 KiB).
	MaxImage = 8126464
	// AnswerMax bounds the answer file.
	AnswerMax = 1024
	// DefaultDir is the folder /etc/init.d/nmb-sysop makes.
	DefaultDir = "/tmp/nmb-sysop"
	// sigBytes is a usign signature: "Ed", the key number (8) and the Ed25519 signature (64).
	sigBytes = 74
	// chunk is the piece Upload copies at a time.
	chunk = 4096
)

// The verbs of a request.
const (
	VerbPrepare = "prepare"
	VerbFlash   = "flash"
	VerbCancel  = "cancel"
	VerbFactory = "factory"
)

// Errors.
var (
	ErrRequest   = errors.New("sysop: request refused before sending")
	ErrNoHelper  = errors.New("sysop: the helper is not reachable")
	ErrAnswer    = errors.New("sysop: the answer file is refused")
	ErrNoReader  = errors.New("sysop: the helper is not ready for an image")
	ErrShortBody = errors.New("sysop: the upload ended before its size")
)

// Answer is the helper's answer file.
type Answer struct {
	ID      string `json:"-"`
	State   string `json:"state"`
	Code    string `json:"code,omitempty"`
	Size    int64  `json:"size,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
	Version string `json:"version,omitempty"`
	MemKB   int64  `json:"mem_kb,omitempty"`
	Where   string `json:"where,omitempty"`
}

// Client talks to the helper in Dir ("" is DefaultDir); Owner is the uid the answer must have
// (0 on the router, a test's own uid).
type Client struct {
	Dir   string
	Owner uint32
}

func (c Client) dir() string {
	if c.Dir == "" {
		return DefaultDir
	}
	return c.Dir
}

// CheckSig takes the base64 line of a usign signature: it must decode to a signature of the
// usign form. The returned text is the line as the helper writes it.
func CheckSig(line string) (string, error) {
	b, err := base64.StdEncoding.Strict().DecodeString(line)
	if err != nil || len(b) != sigBytes || string(b[:2]) != "Ed" {
		return "", ErrRequest
	}
	return line, nil
}

// Field is one field of a request: a name of its verb's allow list and a checked value.
type Field struct{ Name, Value string }

// verbs is the allow list of the channel: each verb with the fields it carries and the check of
// each value. The helper holds the same list (nmb-sysop handle); a verb or field outside it is
// refused here before anything is written. A later package adds a row here and a case there.
var verbs = map[string]map[string]func(string) bool{
	VerbPrepare: {"size": sizeOK, "sig": func(v string) bool { _, err := CheckSig(v); return err == nil }},
	VerbFlash:   {},
	VerbCancel:  {},
	VerbFactory: {},
}

func sizeOK(v string) bool {
	n, err := strconv.ParseInt(v, 10, 64)
	return err == nil && n >= 1 && n <= MaxImage && strconv.FormatInt(n, 10) == v
}

// Ask writes one request (an allow-listed verb and its fields, each once) and wakes the helper;
// it returns the request's id.
func (c Client) Ask(verb string, fields ...Field) (string, error) {
	rule, ok := verbs[verb]
	if !ok || len(fields) != len(rule) {
		return "", ErrRequest
	}
	text := ""
	for i, f := range fields {
		check, known := rule[f.Name]
		for _, g := range fields[:i] {
			known = known && g.Name != f.Name
		}
		if !known || !check(f.Value) {
			return "", ErrRequest
		}
		text += f.Name + "=" + f.Value + "\n"
	}
	id, err := newID()
	if err != nil {
		return "", err
	}
	in := filepath.Join(c.dir(), "in")
	tmp := filepath.Join(in, "ask.tmp")
	_ = os.Remove(tmp) // a leftover of a failed write
	if err := writeNew(tmp, []byte("id="+id+"\nverb="+verb+"\n"+text)); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, filepath.Join(in, "ask")); err != nil {
		return "", err
	}
	return id, c.wake()
}

// Read reads the answer file, only as the owner's regular file of one link.
func (c Client) Read() (Answer, error) {
	f, err := os.OpenFile(filepath.Join(c.dir(), "ans"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return Answer{}, fmt.Errorf("%w: %w", ErrNoHelper, err)
	}
	defer func() { _ = f.Close() }() // read-only
	fi, err := f.Stat()
	if err != nil {
		return Answer{}, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || !fi.Mode().IsRegular() || st.Nlink != 1 || st.Uid != c.Owner || fi.Size() > AnswerMax {
		return Answer{}, ErrAnswer
	}
	b := make([]byte, fi.Size())
	n, err := io.ReadFull(f, b)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return Answer{}, err
	}
	return parseAnswer(b[:n])
}

// parseAnswer reads "key=value" lines; every value is held to the form the helper writes.
func parseAnswer(b []byte) (Answer, error) {
	var a Answer
	for _, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok || !plain(v) {
			return Answer{}, ErrAnswer
		}
		var err error
		switch k {
		case "id":
			a.ID = v
		case "state":
			a.State = v
		case "code":
			a.Code = v
		case "size":
			a.Size, err = number(v)
		case "sha256":
			if v != "" && (len(v) != 64 || !isHex(v)) {
				err = ErrAnswer
			}
			a.SHA256 = v
		case "version":
			a.Version = v
		case "mem_kb":
			a.MemKB, err = number(v)
		case "where":
			a.Where = v
		default:
			err = ErrAnswer
		}
		if err != nil {
			return Answer{}, ErrAnswer
		}
	}
	if !word(a.State) || a.State == "" || !word(a.Code) || !word(a.Where) || !word(a.ID) {
		return Answer{}, ErrAnswer
	}
	return a, nil
}

func number(v string) (int64, error) {
	if v == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0, ErrAnswer
	}
	return n, nil
}

func isHex(v string) bool {
	_, err := hex.DecodeString(v)
	return err == nil && strings.ToLower(v) == v
}

// plain: at most 80 bytes of letters, digits and " ._+~-" (the helper's version text).
func plain(v string) bool {
	if len(v) > 80 {
		return false
	}
	for _, c := range []byte(v) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte(" ._+~-", c) >= 0) {
			return false
		}
	}
	return true
}

// word: lower-case letters, digits and "_" only (a state, a code, an id).
func word(v string) bool {
	for _, c := range []byte(v) {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// Upload copies exactly size bytes of body into the helper's FIFO fw.pipe, chunk by chunk; each
// piece calls tick (the caller's idle timer). The FIFO must be a FIFO and is opened without
// waiting: no reader (the helper is not ready) is ErrNoReader.
func (c Client) Upload(body io.Reader, size int64, tick func()) error {
	f, err := os.OpenFile(filepath.Join(c.dir(), "fw.pipe"), os.O_WRONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNoReader, err)
	}
	defer func() { _ = f.Close() }() // the reader sees the end; a write error is the one reported
	if fi, err := f.Stat(); err != nil || fi.Mode()&os.ModeNamedPipe == 0 {
		return ErrNoReader
	}
	buf := make([]byte, chunk)
	for left := size; left > 0; {
		n, err := body.Read(buf[:min(int64(len(buf)), left)])
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return werr
			}
			left -= int64(n)
			tick()
		}
		if err != nil && left > 0 {
			return ErrShortBody
		}
	}
	return nil
}

func (c Client) wake() error {
	f, err := os.OpenFile(filepath.Join(c.dir(), "wake"), os.O_WRONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNoHelper, err)
	}
	_, err = f.Write([]byte("go\n"))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// newID is 16 lower-case hex digits from the kernel's random source.
func newID() (string, error) {
	var b [8]byte
	if err := kernrand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// writeNew creates name 0600, never through a link or over an old file.
func writeNew(name string, b []byte) error {
	f, err := os.OpenFile(filepath.Clean(name), os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close() // the write error is the one reported
		return err
	}
	return f.Close()
}
