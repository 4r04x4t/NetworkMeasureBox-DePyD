// Package sign signs the box's exported reports (brief R-03 4.13, B4; KF-0264): an Ed25519
// signature over the exact bytes of a dossier or a CSV file, made with the box's own export key.
//
// The signature travels inside the file as its last line (a trailer), so one downloaded file is
// enough to check it, or in a separate file holding the same line (a detached signature). The
// signed bytes are the file without its trailer. The trailer names the public key; the file's
// footer names the key's fingerprint, and a reader compares that fingerprint with the one the box
// shows, since anyone can sign a file with a key of their own.
//
// The private key never leaves the key file (KeyFile); nothing here logs or prints it.
package sign

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// Kind is the trailer form: a comment of the file's own format.
type Kind int

// The trailer forms.
const (
	HTML Kind = iota // <!-- nmb-signature v1 KEY SIG -->
	CSV              // #nmb-signature v1 KEY SIG
)

const (
	magic      = "nmb-signature v1"
	htmlOpen   = "<!-- "
	htmlClose  = " -->"
	csvOpen    = "#"
	maxTrailer = 512 // a trailer line is about 150 bytes
)

// Errors of a check.
var (
	ErrNoSignature = errors.New("sign: the file carries no NMB signature")
	ErrBadFormat   = errors.New("sign: the signature line is malformed")
	ErrMismatch    = errors.New("sign: the signature does not match the file: it was changed or not signed by this key")
)

// Signer holds one box's export key.
type Signer struct{ priv ed25519.PrivateKey }

// NewSigner makes a signer of a 32-byte Ed25519 seed.
func NewSigner(seed []byte) (*Signer, error) {
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("sign: the key file does not hold a 32-byte key")
	}
	return &Signer{priv: ed25519.NewKeyFromSeed(seed)}, nil
}

// Public is the public key.
func (s *Signer) Public() ed25519.PublicKey { return s.priv.Public().(ed25519.PublicKey) }

// Fingerprint is the public key's fingerprint ("SHA256:" and the unpadded base64 of its hash,
// as OpenSSH writes one).
func (s *Signer) Fingerprint() string { return Fingerprint(s.Public()) }

// Fingerprint of a public key.
func Fingerprint(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// Line is the signature line of b (without the line end).
func (s *Signer) Line(b []byte, k Kind) string {
	body := magic + " " + base64.StdEncoding.EncodeToString(s.Public()) + " " +
		base64.StdEncoding.EncodeToString(ed25519.Sign(s.priv, b))
	if k == HTML {
		return htmlOpen + body + htmlClose
	}
	return csvOpen + body
}

// Seal is b with its signature line appended (a line end is put before it when b lacks one).
func (s *Signer) Seal(b []byte, k Kind) []byte {
	out := make([]byte, 0, len(b)+200)
	out = append(out, b...)
	if len(b) > 0 && b[len(b)-1] != '\n' {
		out = append(out, '\n')
	}
	return append(append(out, s.Line(out, k)...), '\n')
}

// Result is a good signature's key.
type Result struct {
	Public      ed25519.PublicKey
	Fingerprint string
}

// Verify checks a file with its trailer (sig nil) or with a detached signature file sig (the
// line Line made over the whole file).
func Verify(file, sig []byte) (Result, error) {
	body, line := file, sig
	if sig == nil {
		var err error
		if body, line, err = split(file); err != nil {
			return Result{}, err
		}
	}
	pub, raw, err := parse(line)
	if err != nil {
		return Result{}, err
	}
	if !ed25519.Verify(pub, body, raw) {
		return Result{}, ErrMismatch
	}
	return Result{Public: pub, Fingerprint: Fingerprint(pub)}, nil
}

// split cuts the last line off a file: the signed bytes and the trailer.
func split(file []byte) (body, line []byte, err error) {
	t := bytes.TrimSuffix(file, []byte("\n"))
	i := bytes.LastIndexByte(t, '\n')
	if i < 0 || len(t)-i-1 > maxTrailer {
		return nil, nil, ErrNoSignature
	}
	line = t[i+1:]
	if !bytes.Contains(line, []byte(magic)) {
		return nil, nil, ErrNoSignature
	}
	return file[:i+1], line, nil
}

// parse reads a signature line in either form.
func parse(line []byte) (ed25519.PublicKey, []byte, error) {
	if len(line) > maxTrailer {
		return nil, nil, ErrBadFormat
	}
	s := strings.TrimRight(string(line), "\r\n")
	switch {
	case len(s) >= len(htmlOpen)+len(htmlClose) && strings.HasPrefix(s, htmlOpen) && strings.HasSuffix(s, htmlClose):
		s = s[len(htmlOpen) : len(s)-len(htmlClose)]
	case strings.HasPrefix(s, csvOpen):
		s = s[len(csvOpen):]
	default:
		return nil, nil, ErrBadFormat
	}
	f := strings.Fields(s)
	if len(f) != 4 || f[0]+" "+f[1] != magic {
		return nil, nil, ErrBadFormat
	}
	pub, err1 := base64.StdEncoding.Strict().DecodeString(f[2])
	raw, err2 := base64.StdEncoding.Strict().DecodeString(f[3])
	if err1 != nil || err2 != nil || len(pub) != ed25519.PublicKeySize || len(raw) != ed25519.SignatureSize {
		return nil, nil, fmt.Errorf("%w: key or signature", ErrBadFormat)
	}
	return pub, raw, nil
}
