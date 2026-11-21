package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sshBlob joins length-prefixed strings the way the SSH wire format does.
func sshBlob(parts ...[]byte) []byte {
	var b []byte
	for _, p := range parts {
		b = binary.BigEndian.AppendUint32(b, uint32(len(p))) // #nosec G115 -- test blobs are a few bytes
		b = append(b, p...)
	}
	return b
}

// throwawaySSHLine is a made-up public key line built at test time (no real key, never committed).
func throwawaySSHLine(typ string, blob []byte, comment string) string {
	l := typ + " " + base64.StdEncoding.EncodeToString(blob)
	if comment != "" {
		l += " " + comment
	}
	return l + "\n"
}

func ed25519Blob(seed byte) []byte {
	return sshBlob([]byte("ssh-ed25519"), bytes.Repeat([]byte{seed}, 32))
}

func rsaBlob(bits int) []byte {
	return sshBlob([]byte("ssh-rsa"), []byte{1, 0, 1}, modulus(bits))
}

// A3-R37 (K4) private-key-refused, type-refused: only public key lines of the allowed types.
func TestPubkeyRefused(t *testing.T) {
	good := throwawaySSHLine("ssh-ed25519", ed25519Blob(7), "")
	dash := strings.Repeat("-", 5) // PEM armour built at run time: no key-shaped text in the tree
	cases := map[string]string{
		"openssh private": dash + "BEGIN OPENSSH " + "PRIVATE KEY" + dash + "\nb3BlbnNzaC1rZXktdjE=\n",
		"pem private":     dash + "BEGIN RSA " + "PRIVATE KEY" + dash + "\nMIIE\n",
		"pem public":      dash + "BEGIN PUBLIC KEY" + dash + "\nMCow\n",
		"two lines":       good + good,
		"ssh-dss":         throwawaySSHLine("ssh-dss", sshBlob([]byte("ssh-dss"), []byte{1}, []byte{1}, []byte{1}, []byte{1}), ""),
		"rsa 2048":        throwawaySSHLine("ssh-rsa", rsaBlob(2048), ""),
		"type mismatch":   throwawaySSHLine("ssh-ed25519", sshBlob([]byte("ssh-rsa"), bytes.Repeat([]byte{1}, 32)), ""),
		"short ed25519":   throwawaySSHLine("ssh-ed25519", sshBlob([]byte("ssh-ed25519"), []byte{1, 2}), ""),
		"not base64":      "ssh-ed25519 !!!!\n",
		"empty":           "",
		"leading space":   " " + good,
		"options prefix":  `command="x" ` + good,
	}
	for name, in := range cases {
		if _, err := ParseSSHPublicKey([]byte(in)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// the image's dropbear has no ECC and sk-* keys are not used: one fixed message for each
	for _, typ := range []string{"ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521"} {
		curve := strings.TrimPrefix(typ, "ecdsa-sha2-")
		cases[typ] = throwawaySSHLine(typ, sshBlob([]byte(typ), []byte(curve), []byte{4, 1, 2}), "")
	}
	// the type names are put together at run time: nothing address-shaped or token-shaped in the tree
	const host = "openssh" + "." + "com"
	skEd, skEc := "sk-"+"ssh-ed25519"+"@"+host, "sk-"+"ecdsa-sha2-nistp256"+"@"+host
	cases[skEd] = throwawaySSHLine(skEd, sshBlob([]byte(skEd), bytes.Repeat([]byte{3}, 32), []byte("ssh:")), "")
	cases[skEc] = throwawaySSHLine(skEc, sshBlob([]byte(skEc), []byte("nistp256"), []byte{4, 1}, []byte("ssh:")), "")
	for _, typ := range []string{"ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521", skEd, skEc, "ssh-dss"} {
		if _, err := ParseSSHPublicKey([]byte(cases[typ])); !errors.Is(err, errKeyType) {
			t.Errorf("%s: error %v, want the fixed type message", typ, err)
		}
	}
	for _, in := range []string{good, throwawaySSHLine("ssh-rsa", rsaBlob(3072), "x@y")} {
		if _, err := ParseSSHPublicKey([]byte(in)); err != nil {
			t.Errorf("good key refused: %v", err)
		}
	}
}

// rsaParts is an RSA blob from raw exponent and modulus bytes, as given (no canonical form made).
func rsaParts(e, n []byte) string {
	return throwawaySSHLine("ssh-rsa", sshBlob([]byte("ssh-rsa"), e, n), "")
}

// modulus is a canonical mpint of an odd number with exactly bits bits.
func modulus(bits int) []byte {
	n := new(big.Int).Lsh(big.NewInt(1), uint(bits-1)) // #nosec G115 -- test sizes are small positive numbers
	n.SetBit(n, 0, 1)
	b := n.Bytes()
	if b[0]&0x80 != 0 {
		b = append([]byte{0}, b...)
	}
	return b
}

// A3-R37 (K4), re-check finding 1: the image's dropbear 2022.82 loads no RSA modulus above 8192
// bits, so such a key is a lock-out; the blob must be the one canonical form of the key.
func TestPubkeyRSABounds(t *testing.T) {
	e := []byte{1, 0, 1}
	for bits, ok := range map[int]bool{1024: false, 2048: false, 3071: false, 3072: true, 3073: true, 4096: true,
		8191: true, 8192: true, 8193: false, 8200: false, 16384: false} {
		_, err := ParseSSHPublicKey([]byte(rsaParts(e, modulus(bits))))
		if (err == nil) != ok {
			t.Errorf("%d bits: error %v, want accepted=%v", bits, err, ok)
		}
	}
	n := modulus(3072)
	even := append([]byte{}, n...)
	even[len(even)-1] = 0
	exp65 := []byte{1, 0, 0, 0, 0, 0, 0, 0, 1} // 2^64 + 1: canonical, odd, 65 bits
	bad := map[string]string{
		"modulus without its zero byte (negative)": rsaParts(e, n[1:]),
		"modulus with two leading zero bytes":      rsaParts(e, append([]byte{0}, n...)),
		"modulus with a needless zero byte":        rsaParts(e, append([]byte{0}, modulus(3071)...)),
		"modulus empty":                            rsaParts(e, nil),
		"modulus even":                             rsaParts(e, even),
		"exponent empty":                           rsaParts(nil, n),
		"exponent zero byte":                       rsaParts([]byte{0}, n),
		"exponent 3":                               rsaParts([]byte{3}, n),
		"exponent 65535":                           rsaParts([]byte{0, 0xff, 0xff}, n),
		"exponent even":                            rsaParts([]byte{1, 0, 2}, n),
		"exponent with a leading zero":             rsaParts([]byte{0, 1, 0, 1}, n),
		"exponent negative":                        rsaParts([]byte{0x81, 0, 1}, n),
		"exponent of 65 bits":                      rsaParts(exp65, n),
		"bytes after the blob":                     throwawaySSHLine("ssh-rsa", append(sshBlob([]byte("ssh-rsa"), e, n), 0), ""),
		"a fourth string":                          throwawaySSHLine("ssh-rsa", sshBlob([]byte("ssh-rsa"), e, n, []byte{1}), ""),
		"ed25519 with bytes after the blob":        throwawaySSHLine("ssh-ed25519", append(ed25519Blob(1), 0, 0, 0, 0), ""),
		"ed25519 of 33 bytes":                      throwawaySSHLine("ssh-ed25519", sshBlob([]byte("ssh-ed25519"), bytes.Repeat([]byte{1}, 33)), ""),
		"ed25519 of 31 bytes":                      throwawaySSHLine("ssh-ed25519", sshBlob([]byte("ssh-ed25519"), bytes.Repeat([]byte{1}, 31)), ""),
	}
	for name, in := range bad {
		if _, err := ParseSSHPublicKey([]byte(in)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// the largest exponent that is accepted: 64 bits, odd
	if _, err := ParseSSHPublicKey([]byte(rsaParts(append([]byte{0}, bytes.Repeat([]byte{0xff}, 8)...), n))); err != nil {
		t.Errorf("exponent of 64 bits refused: %v", err)
	}
}

// A3-R37 (K4) comment-dropped, mode 0600; the fingerprint is the OpenSSH SHA-256 form; nothing
// of the key body reaches stdout.
func TestPubkeyStaged(t *testing.T) {
	d := t.TempDir()
	blob := ed25519Blob(9)
	in := filepath.Join(d, "k.pub")
	if err := os.WriteFile(in, []byte(throwawaySSHLine("ssh-ed25519", blob, "someone@somehost")), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	staged, body := filepath.Join(d, "authorized_keys"), filepath.Join(d, "body")
	if rc := run([]string{"pubkey", "-in", in, "-out", staged, "-body", body}, &out, &out); rc != 0 {
		t.Fatalf("rc %d: %s", rc, out.String())
	}
	b64 := base64.StdEncoding.EncodeToString(blob)
	got, _ := os.ReadFile(staged) // #nosec G304 -- the test's own temporary file
	if string(got) != "ssh-ed25519 "+b64+"\n" {
		t.Errorf("staged %q", got)
	}
	gb, _ := os.ReadFile(body) // #nosec G304 -- the test's own temporary file
	if string(gb) != b64+"\n" {
		t.Errorf("body file %q", gb)
	}
	for _, p := range []string{staged, body} {
		if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %o", p, st.Mode().Perm())
		}
	}
	sum := sha256.Sum256(blob)
	want := "ssh-ed25519 SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:]) + "\n"
	if out.String() != want || strings.Contains(out.String(), b64) {
		t.Errorf("stdout %q, want %q", out.String(), want)
	}
	if rc := run([]string{"pubkey", "-in", in, "-out", staged, "-body", body}, &out, &out); rc == 0 {
		t.Error("existing staged file overwritten")
	}
}

func FuzzParseSSHPublicKey(f *testing.F) {
	f.Add([]byte(throwawaySSHLine("ssh-ed25519", ed25519Blob(1), "c")))
	f.Add([]byte(throwawaySSHLine("ecdsa-sha2-nistp256", sshBlob([]byte("ecdsa-sha2-nistp256"), []byte("nistp256"), []byte{4}), "")))
	f.Fuzz(func(t *testing.T, b []byte) {
		k, err := ParseSSHPublicKey(b)
		if err == nil && (!keyTypes[k.Type] || strings.ContainsAny(k.Body, " \n")) {
			t.Fatalf("accepted %q", b)
		}
	})
}

func testManifest(name string, body []byte) string {
	sum := sha256.Sum256(body)
	return "nmb-ipk-manifest 1\nfile " + name + "\nsize " + itoa(len(body)) + "\nsha256 " + hex.EncodeToString(sum[:]) + "\n"
}

func itoa(n int) string { return big.NewInt(int64(n)).String() }

// A3-R18: ipktool check compares file name, size and SHA-256.
func TestCheckManifest(t *testing.T) {
	d := t.TempDir()
	ipk := filepath.Join(d, "nmbd_1_mips_24kc.ipk")
	body := []byte("package bytes")
	if err := os.WriteFile(ipk, body, 0o600); err != nil {
		t.Fatal(err)
	}
	other := append([]byte(nil), body...)
	other[0] ^= 1
	cases := map[string]struct {
		man  string
		want int
	}{
		"match":      {testManifest("nmbd_1_mips_24kc.ipk", body), 0},
		"other name": {testManifest("nmbd_2_mips_24kc.ipk", body), 1},
		"size":       {strings.Replace(testManifest("nmbd_1_mips_24kc.ipk", body), "size 13", "size 14", 1), 1},
		"sha":        {testManifest("nmbd_1_mips_24kc.ipk", other), 1},
		"extra line": {testManifest("nmbd_1_mips_24kc.ipk", body) + "x\n", 1},
	}
	for name, c := range cases {
		m := filepath.Join(d, name+".manifest")
		if err := os.WriteFile(m, []byte(c.man), 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if rc := run([]string{"check", "-manifest", m, "-ipk", ipk}, &out, &out); rc != c.want {
			t.Errorf("%s: rc %d, want %d (%s)", name, rc, c.want, out.String())
		}
	}
}

func FuzzParseManifest(f *testing.F) {
	f.Add([]byte(testManifest("a.ipk", []byte("x"))))
	f.Fuzz(func(t *testing.T, b []byte) {
		m, err := ParseManifest(b)
		if err == nil && (m.Size < 0 || !manifestFileRE.MatchString(m.File) || !sha256RE.MatchString(m.SHA256)) {
			t.Fatalf("accepted %q", b)
		}
	})
}

// tplinkHead is a synthetic TP-Link v1 header with the given fw_length and rootfs offset/length.
func tplinkHead(fwLen, rootOfs, rootLen uint32) []byte {
	h := make([]byte, tplinkHeaderLen)
	binary.BigEndian.PutUint32(h[offHeaderVersion:], tplinkVersionV1)
	binary.BigEndian.PutUint32(h[offFwLength:], fwLen)
	binary.BigEndian.PutUint32(h[offRootfsOfs:], rootOfs)
	binary.BigEndian.PutUint32(h[offRootfsLen:], rootLen)
	return h
}

// A3-R20: the size rule of 6.4 on synthetic headers: fits, one byte over, overlay one block short,
// file longer than fw_length; the limit is fw_length 0x7C0000, the end is rounded to 64 KiB.
func TestImageRoom(t *testing.T) {
	const fw, start = 0x7c0000, 0x22be18
	limit := uint32(fw - defaultOverlay - start) // the largest squashfs that leaves 1 MiB
	cases := []struct {
		name      string
		root      uint32
		file      int64
		ok        bool
		overlayIs int64
	}{
		{"fits exactly", limit, 5_000_000, true, defaultOverlay},
		{"one byte over", limit + 1, 5_000_000, false, defaultOverlay - eraseBlock},
		{"rounding: 1 byte past a block", 0x5b0000 - start + 1, 5_000_000, true, fw - 0x5c0000},
		{"file longer than fw_length", 3_000_000, fw + 1, false, fw - 0x510000},
	}
	for _, c := range cases {
		r, err := ParseImageRoom(tplinkHead(fw, start, c.root), c.file)
		if err != nil {
			t.Fatal(err)
		}
		if r.Overlay != c.overlayIs {
			t.Errorf("%s: overlay %d, want %d", c.name, r.Overlay, c.overlayIs)
		}
		if err := r.Check(defaultOverlay); (err == nil) != c.ok {
			t.Errorf("%s: check %v, want ok=%v", c.name, err, c.ok)
		}
	}
	if _, err := ParseImageRoom(make([]byte, tplinkHeaderLen), 1); err == nil {
		t.Error("a header without the v1 version accepted")
	}
}
