package main

// A stand-in ssh agent for tools/router/key-login-test.sh. It holds NO private key: it lists the
// one public key of an authorized_keys file and answers every sign request with a made-up
// signature of the right shape. An ssh client that uses it gets as far as the server's signature
// check, which shows that the server loaded the key with its own key reader; the login itself
// can never succeed through this agent.

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
)

// The ssh agent protocol's message numbers and limits (draft-miller-ssh-agent, sections 5.1, 5.3).
const (
	agentFailure           = 5
	agentRequestIdentities = 11
	agentIdentitiesAnswer  = 12
	agentSignRequest       = 13
	agentSignResponse      = 14
	agentRSASHA256         = 2
	agentRSASHA512         = 4
	agentMaxMessage        = 256 << 10
	ed25519SigLen          = 64
	madeUpSigByte          = 0x01
)

// agentKey reads the one "TYPE BASE64" line of an authorized_keys file as it lies there. The size
// rules of ParseSSHPublicKey are not applied: the test asks the server what it makes of this key.
func agentKey(data []byte) (SSHKey, error) {
	f := strings.Fields(strings.TrimSuffix(string(data), "\n"))
	if len(f) != 2 || !keyTypes[f[0]] {
		return SSHKey{}, errors.New("not one TYPE BASE64 line of an accepted type")
	}
	blob, err := base64.StdEncoding.Strict().DecodeString(f[1])
	if err != nil {
		return SSHKey{}, errors.New("key body is not base64")
	}
	s, err := sshStrings(blob)
	if err != nil || len(s) < 2 || string(s[0]) != f[0] {
		return SSHKey{}, errors.New("key blob malformed")
	}
	return SSHKey{Type: f[0], Blob: blob, Body: f[1]}, nil
}

// madeUpSignature has the form the client expects for the key type and the hash the flags ask
// for, and a body of fixed bytes as long as a real signature. It verifies under no key.
func madeUpSignature(k SSHKey, flags uint32) []byte {
	format, size := k.Type, ed25519SigLen
	if k.Type == "ssh-rsa" {
		s, _ := sshStrings(k.Blob) // checked by agentKey
		size = len(bytes.TrimLeft(s[len(s)-1], "\x00"))
		switch {
		case flags&agentRSASHA512 != 0:
			format = "rsa-sha2-512"
		case flags&agentRSASHA256 != 0:
			format = "rsa-sha2-256"
		}
	}
	return sshBlobOf([]byte(format), bytes.Repeat([]byte{madeUpSigByte}, size))
}

// sshBlobOf joins length-prefixed strings (big-endian uint32 lengths).
func sshBlobOf(parts ...[]byte) []byte {
	var b []byte
	for _, p := range parts {
		b = binary.BigEndian.AppendUint32(b, uint32(len(p))) // #nosec G115 -- parts are bounded by agentMaxMessage
		b = append(b, p...)
	}
	return b
}

// agentReply answers one request: the key list, a made-up signature for the listed key, or failure.
func agentReply(k SSHKey, msg []byte) []byte {
	if len(msg) == 0 {
		return []byte{agentFailure}
	}
	switch msg[0] {
	case agentRequestIdentities:
		return append([]byte{agentIdentitiesAnswer, 0, 0, 0, 1}, sshBlobOf(k.Blob, nil)...)
	case agentSignRequest:
		body := msg[1:]
		if len(body) < 4 {
			return []byte{agentFailure}
		}
		flags := binary.BigEndian.Uint32(body[len(body)-4:])
		s, err := sshStrings(body[:len(body)-4])
		if err != nil || len(s) != 2 || !bytes.Equal(s[0], k.Blob) {
			return []byte{agentFailure}
		}
		return append([]byte{agentSignResponse}, sshBlobOf(madeUpSignature(k, flags))...)
	}
	return []byte{agentFailure}
}

// serveAgent answers the requests of one connection until it ends.
func serveAgent(c io.ReadWriter, k SSHKey) error {
	for {
		var head [4]byte
		if _, err := io.ReadFull(c, head[:]); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		n := binary.BigEndian.Uint32(head[:])
		if n == 0 || n > agentMaxMessage {
			return errors.New("agent message length out of range")
		}
		msg := make([]byte, n)
		if _, err := io.ReadFull(c, msg); err != nil {
			return err
		}
		if _, err := c.Write(sshBlobOf(agentReply(k, msg))); err != nil {
			return err
		}
	}
}

// cmdAgent: ipktool agent -sock PATH -key AUTHORIZED_KEYS. Serves one connection at a time on a
// new unix socket of mode 0600 until the process is ended; prints one line when it listens.
func cmdAgent(args []string, stdout io.Writer) error {
	fset := flag.NewFlagSet("agent", flag.ContinueOnError)
	sock, key := fset.String("sock", "", ""), fset.String("key", "", "")
	if err := parse(fset, args, sock, key); err != nil {
		return err
	}
	data, err := readLimited(*key, maxSSHKeyFile+1)
	if err != nil {
		return err
	}
	k, err := agentKey(data)
	if err != nil {
		return err
	}
	l, err := net.Listen("unix", filepath.Clean(*sock))
	if err != nil {
		return err
	}
	defer l.Close()
	if err := os.Chmod(filepath.Clean(*sock), 0o600); err != nil { // #nosec G302 -- 0600 is the tightest mode a socket can use
		return err
	}
	if _, err := fmt.Fprintln(stdout, "agent without a private key: listening"); err != nil {
		return err
	}
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		_ = serveAgent(c, k) // a broken connection ends that client only
		_ = c.Close()
	}
}
