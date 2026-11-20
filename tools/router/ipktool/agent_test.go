package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"testing"
)

// agentAsk sends one agent message over a pipe to serveAgent and returns the reply's body.
func agentAsk(t *testing.T, k SSHKey, msg []byte) []byte {
	t.Helper()
	client, server := net.Pipe()
	done := make(chan error, 1)
	go func() { done <- serveAgent(server, k) }()
	if _, err := client.Write(sshBlobOf(msg)); err != nil {
		t.Fatal(err)
	}
	var head [4]byte
	if _, err := io.ReadFull(client, head[:]); err != nil {
		t.Fatal(err)
	}
	body := make([]byte, binary.BigEndian.Uint32(head[:]))
	if _, err := io.ReadFull(client, body); err != nil {
		t.Fatal(err)
	}
	_ = client.Close()
	_ = server.Close()
	<-done
	return body
}

func agentTestKey(t *testing.T, typ string, blob []byte) SSHKey {
	t.Helper()
	k, err := agentKey([]byte(typ + " " + base64.StdEncoding.EncodeToString(blob) + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// Re-check finding 1: the test agent lists exactly the staged key and holds no private key: its
// "signature" is fixed bytes of the right shape, for the listed key only.
func TestAgentListsAndMakesUpSignatures(t *testing.T) {
	ed := agentTestKey(t, "ssh-ed25519", ed25519Blob(5))
	got := agentAsk(t, ed, []byte{agentRequestIdentities})
	want := append([]byte{agentIdentitiesAnswer, 0, 0, 0, 1}, sshBlobOf(ed.Blob, nil)...)
	if !bytes.Equal(got, want) {
		t.Errorf("identities answer %x, want %x", got, want)
	}
	sign := func(k SSHKey, blob []byte, flags uint32) []byte {
		req := append([]byte{agentSignRequest}, sshBlobOf(blob, []byte("session data"))...)
		return agentAsk(t, k, binary.BigEndian.AppendUint32(req, flags))
	}
	wantSig := func(format string, size int) []byte {
		return append([]byte{agentSignResponse}, sshBlobOf(sshBlobOf([]byte(format), bytes.Repeat([]byte{madeUpSigByte}, size)))...)
	}
	if got := sign(ed, ed.Blob, 0); !bytes.Equal(got, wantSig("ssh-ed25519", ed25519SigLen)) {
		t.Errorf("ed25519 answer %x", got)
	}
	// an RSA key of 16384 bits is served too: the agent applies no size rule, the server decides
	for _, bits := range []int{3072, 16384} {
		rsa := agentTestKey(t, "ssh-rsa", rsaBlob(bits))
		for flags, format := range map[uint32]string{0: "ssh-rsa", agentRSASHA256: "rsa-sha2-256", agentRSASHA512: "rsa-sha2-512"} {
			if got := sign(rsa, rsa.Blob, flags); !bytes.Equal(got, wantSig(format, bits/8)) {
				t.Errorf("rsa %d flags %d: answer of %d bytes", bits, flags, len(got))
			}
		}
	}
	for name, msg := range map[string][]byte{
		"a key that is not listed": append(append([]byte{agentSignRequest}, sshBlobOf(ed25519Blob(6), []byte("d"))...), 0, 0, 0, 0),
		"a short sign request":     {agentSignRequest, 0, 0},
		"an unknown request":       {99},
		"a truncated sign request": append([]byte{agentSignRequest}, 0, 0, 0, 9, 1, 0, 0, 0, 0),
	} {
		if got := agentAsk(t, ed, msg); !bytes.Equal(got, []byte{agentFailure}) {
			t.Errorf("%s: answer %x, want failure", name, got)
		}
	}
}

func TestAgentKeyRefuses(t *testing.T) {
	good := base64.StdEncoding.EncodeToString(ed25519Blob(1))
	for name, in := range map[string]string{
		"empty":         "",
		"comment kept":  "ssh-ed25519 " + good + " someone\n",
		"other type":    "ssh-dss " + good + "\n",
		"not base64":    "ssh-ed25519 !!!!\n",
		"type mismatch": "ssh-rsa " + good + "\n",
		"two lines":     "ssh-ed25519 " + good + "\nssh-ed25519 " + good + "\n",
	} {
		if _, err := agentKey([]byte(in)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestAgentMessageLimits(t *testing.T) {
	ed := agentTestKey(t, "ssh-ed25519", ed25519Blob(5))
	for name, head := range map[string][]byte{"empty message": {0, 0, 0, 0}, "too long": {0, 4, 0, 1}} {
		client, server := net.Pipe()
		done := make(chan error, 1)
		go func() { done <- serveAgent(server, ed) }()
		if _, err := client.Write(head); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err == nil {
			t.Errorf("%s: served", name)
		}
		_ = client.Close()
		_ = server.Close()
	}
}

func FuzzAgentReply(f *testing.F) {
	f.Add([]byte{agentRequestIdentities})
	f.Add(append([]byte{agentSignRequest}, sshBlobOf(ed25519Blob(5), []byte("d"), nil)...))
	k := SSHKey{Type: "ssh-ed25519", Blob: ed25519Blob(5)}
	f.Fuzz(func(t *testing.T, msg []byte) {
		if r := agentReply(k, msg); len(r) == 0 {
			t.Fatal("empty reply")
		}
	})
}
