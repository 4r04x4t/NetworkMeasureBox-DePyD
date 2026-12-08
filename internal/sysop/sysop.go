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
	"io"
	"os"
	"path/filepath"
	"slices"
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

// Error is an error of the channel; the values are constants (no data of the router binary).
type Error string

func (e Error) Error() string { return "sysop: " + string(e) }

// Errors.
const (
	ErrRequest   Error = "request refused"
	ErrNoHelper  Error = "no helper"
	ErrAnswer    Error = "bad answer"
	ErrNoReader  Error = "no reader"
	ErrShortBody Error = "short body"
)

// Answer is the helper's answer file.
type Answer struct {
	ID      string    `json:"-"`
	State   string    `json:"state"`
	Code    string    `json:"code,omitempty"`
	Size    int64     `json:"size,omitempty"`
	SHA256  string    `json:"sha256,omitempty"`
	Version string    `json:"version,omitempty"`
	MemKB   int64     `json:"mem_kb,omitempty"`
	Where   string    `json:"where,omitempty"`
	_       [0]func() // not comparable: no equality code is generated for it (the router build's size)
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

// verbFields is the allow list of the channel: each verb with the fields it carries, in their
// order (fieldOK checks each value); ok false is a verb outside the list. The helper holds the
// same list (nmb-sysop VERBS); a verb or field outside it is refused here before anything is
// written. A later package adds a case here, its fields' checks in fieldOK, and one in the helper.
func verbFields(verb string) (fields []string, ok bool) {
	switch verb {
	case VerbPrepare:
		return []string{"size", "sig"}, true
	case VerbFlash, VerbCancel, VerbFactory:
		return nil, true
	}
	return nil, false
}

// fieldOK checks the value of one field of the list.
func fieldOK(name, v string) bool {
	switch name {
	case "size":
		return sizeOK(v)
	case "sig":
		_, err := CheckSig(v)
		return err == nil
	}
	return false
}

func sizeOK(v string) bool {
	n, err := strconv.ParseInt(v, 10, 64)
	return err == nil && n >= 1 && n <= MaxImage && strconv.FormatInt(n, 10) == v
}

// Ask writes one request (an allow-listed verb and its fields, each once) and wakes the helper;
// it returns the request's id.
func (c Client) Ask(verb string, fields ...Field) (string, error) {
	names, known := verbFields(verb)
	if !known || len(fields) != len(names) {
		return "", ErrRequest
	}
	text := ""
	for i, f := range fields {
		if f.Name != names[i] || !fieldOK(f.Name, f.Value) {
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
		return Answer{}, ErrNoHelper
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

// answerKeys are the keys of the answer file, in the order of parseAnswer's values.
var answerKeys = [...]string{"id", "state", "code", "size", "sha256", "version", "mem_kb", "where"}

// parseAnswer reads "key=value" lines; every value is held to the form the helper writes.
func parseAnswer(b []byte) (Answer, error) {
	var v [len(answerKeys)]string
	for _, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		k, val, _ := strings.Cut(line, "=")
		i := slices.Index(answerKeys[:], k)
		if i < 0 || !plain(val) {
			return Answer{}, ErrAnswer
		}
		v[i] = val
	}
	a := Answer{ID: v[0], State: v[1], Code: v[2], SHA256: v[4], Version: v[5], Where: v[7]}
	var err1, err2 error
	a.Size, err1 = number(v[3])
	a.MemKB, err2 = number(v[6])
	// the sha256 is lower-case hex as sha256sum writes it
	if err1 != nil || err2 != nil || a.State == "" || (a.SHA256 != "" && len(a.SHA256) != 64) ||
		!word(a.State+a.Code+a.Where+a.ID+a.SHA256) {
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
		return ErrNoReader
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
		return ErrNoHelper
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
