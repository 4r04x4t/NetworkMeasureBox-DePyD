package main

// The owner's ssh public key for the NMB image (brief RT-1043a3 9.5.1, K4). The key is read from
// a file path, never from argv; the staged copy holds only "TYPE BASE64" (the comment, which often
// names a person and a host, is dropped); only the type and the SHA-256 fingerprint are printed.

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxSSHKeyFile = 16 << 10
	minRSABits    = 3072
	// maxRSABits: dropbear 2022.82 reads no mpint longer than 8240 bits (buffer.c BUF_MAX_MPINT),
	// so it cannot load a larger modulus and denies the login.
	maxRSABits    = 8192
	minRSAExp     = 65537
	maxRSAExpBits = 64
	ed25519KeyLen = 32
)

// keyTypes are the accepted OpenSSH public key types (K4): the two that the image's dropbear
// 2022.82 verifies. OpenWrt builds it without ECC (DROPBEAR_ECC off), so an ECDSA key would lock
// the owner out; sk-* keys need a token and are not used. The recipe checks the staged type
// against the built image's own dropbear as well.
var keyTypes = map[string]bool{
	"ssh-ed25519": true,
	"ssh-rsa":     true,
}

// errKeyType is the one message for every other type (ECDSA, sk-*, ssh-dss, unknown).
var errKeyType = errors.New("key type not accepted: only ssh-ed25519 and ssh-rsa (3072 to 8192 bits) work with the image's dropbear")

// SSHKey is one checked public key: its type, its decoded blob and its base64 body.
type SSHKey struct {
	Type string
	Blob []byte
	Body string
}

// Fingerprint is the OpenSSH SHA-256 fingerprint (what ssh-keygen -l prints).
func (k SSHKey) Fingerprint() string {
	sum := sha256.Sum256(k.Blob)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// ParseSSHPublicKey accepts exactly one line "TYPE BASE64 [comment]" of an allowed type whose
// blob decodes and names the same type; private keys, PEM blocks and extra lines are refused.
func ParseSSHPublicKey(data []byte) (SSHKey, error) {
	if len(data) > maxSSHKeyFile {
		return SSHKey{}, errors.New("key file too long")
	}
	if bytes.Contains(data, []byte("PRIVATE KEY")) || bytes.Contains(data, []byte("-----BEGIN")) {
		return SSHKey{}, errors.New("this is a private key or a PEM block, not a public key line")
	}
	text := strings.TrimSuffix(string(data), "\n")
	if text == "" || strings.ContainsAny(text, "\n\r\x00") {
		return SSHKey{}, errors.New("the file must hold exactly one key line")
	}
	f := strings.Fields(text)
	if len(f) < 2 || !strings.HasPrefix(text, f[0]+" ") {
		return SSHKey{}, errors.New("not a TYPE BASE64 [comment] line")
	}
	if !keyTypes[f[0]] {
		return SSHKey{}, errKeyType
	}
	blob, err := base64.StdEncoding.Strict().DecodeString(f[1])
	if err != nil {
		return SSHKey{}, errors.New("key body is not base64")
	}
	if err := checkBlob(f[0], blob); err != nil {
		return SSHKey{}, err
	}
	return SSHKey{Type: f[0], Blob: blob, Body: f[1]}, nil
}

// sshStrings splits an SSH wire blob into its length-prefixed strings (big-endian uint32 lengths).
func sshStrings(b []byte) ([][]byte, error) {
	var out [][]byte
	for len(b) > 0 {
		if len(b) < 4 {
			return nil, errors.New("key blob truncated")
		}
		n := binary.BigEndian.Uint32(b)
		if uint64(n) > uint64(len(b)-4) { // #nosec G115 -- len(b) >= 4 here, so len(b)-4 is not negative
			return nil, errors.New("key blob truncated")
		}
		out = append(out, b[4:4+n])
		b = b[4+n:]
	}
	return out, nil
}

// mpint reads a positive SSH mpint in its one canonical form (RFC 4251 section 5): not empty
// (zero), the sign bit clear, and a leading zero byte only where the next byte has its top bit
// set. dropbear compares the stored key with the offered one byte by byte, so any other form of
// the same number would be a key no client offers.
func mpint(b []byte) (*big.Int, error) {
	switch {
	case len(b) == 0:
		return nil, errors.New("RSA key holds a zero number")
	case b[0]&0x80 != 0:
		return nil, errors.New("RSA key holds a negative number")
	case b[0] == 0 && (len(b) == 1 || b[1]&0x80 == 0):
		return nil, errors.New("RSA key holds a number with a redundant leading zero byte")
	}
	return new(big.Int).SetBytes(b), nil
}

// checkRSA: the exponent is odd, at least minRSAExp and at most maxRSAExpBits long; the modulus
// is odd and has minRSABits to maxRSABits bits.
func checkRSA(eb, nb []byte) error {
	e, err := mpint(eb)
	if err != nil {
		return err
	}
	n, err := mpint(nb)
	if err != nil {
		return err
	}
	if e.BitLen() > maxRSAExpBits || e.Bit(0) == 0 || e.Cmp(big.NewInt(minRSAExp)) < 0 {
		return fmt.Errorf("RSA exponent must be odd, at least %d and at most %d bits long", minRSAExp, maxRSAExpBits)
	}
	if bits := n.BitLen(); bits < minRSABits || bits > maxRSABits {
		return fmt.Errorf("RSA key has %d bits, %d to %d are accepted", bits, minRSABits, maxRSABits)
	}
	if n.Bit(0) == 0 {
		return errors.New("RSA modulus is even")
	}
	return nil
}

// checkBlob: the blob is its type and the key and nothing else: ed25519 keys are one string of
// 32 bytes, RSA keys an exponent and a modulus that pass checkRSA.
func checkBlob(typ string, blob []byte) error {
	s, err := sshStrings(blob)
	if err != nil {
		return err
	}
	if len(s) == 0 || string(s[0]) != typ {
		return errors.New("key blob does not begin with its type")
	}
	want := map[string]int{"ssh-ed25519": 2, "ssh-rsa": 3}
	switch {
	case len(s) != want[typ]:
		return errors.New("key blob malformed")
	case typ == "ssh-rsa":
		return checkRSA(s[1], s[2])
	case len(s[1]) != ed25519KeyLen:
		return errors.New("ed25519 key has the wrong length")
	}
	return nil
}

// writeNew creates path with mode 0600; an existing file is never overwritten.
func writeNew(path string, body []byte) error {
	f, err := os.OpenFile(filepath.Clean(path), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- the recipe's own staging path
	if err != nil {
		return err
	}
	if _, err := f.Write(body); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// cmdPubkey: ipktool pubkey -in FILE -out STAGED -body BODYFILE. STAGED gets "TYPE BASE64\n",
// BODYFILE "BASE64\n" (for grep -F -f, so the body is never an argument); stdout gets only
// "TYPE FINGERPRINT".
func cmdPubkey(args []string, stdout io.Writer) error {
	fset := flag.NewFlagSet("pubkey", flag.ContinueOnError)
	in, out, body := fset.String("in", "", ""), fset.String("out", "", ""), fset.String("body", "", "")
	if err := parse(fset, args, in, out, body); err != nil {
		return err
	}
	data, err := readLimited(*in, maxSSHKeyFile+1)
	if err != nil {
		return err
	}
	k, err := ParseSSHPublicKey(data)
	if err != nil {
		return err
	}
	if err := writeNew(*out, []byte(k.Type+" "+k.Body+"\n")); err != nil {
		return err
	}
	if err := writeNew(*body, []byte(k.Body+"\n")); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "%s %s\n", k.Type, k.Fingerprint())
	return err
}

// readLimited reads at most limit bytes of path (a longer file is caught by the parser's limit).
func readLimited(path string, limit int64) ([]byte, error) {
	f, err := os.Open(filepath.Clean(path)) // #nosec G304 -- the owner names the key file
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}
