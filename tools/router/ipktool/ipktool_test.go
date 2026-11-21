package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha512"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/testbed/tier"
)

var testMeta = Meta{Name: "nmbd", Version: "0.0.0~gabc1234", Arch: "mips_24kc", Depends: "libc", RequireUser: "nmb=372:nmb=372", Description: "test"}

// throwawayKey makes a key for this test only, from a fixed seed; it never leaves the test.
func throwawayKey(t *testing.T, seed byte) SecretKey {
	t.Helper()
	s := bytes.Repeat([]byte{seed}, ed25519.SeedSize)
	return SecretKey{KeyNum: [8]byte{seed, 1, 2, 3, 4, 5, 6, 7}, Key: ed25519.NewKeyFromSeed(s)}
}

func untar(t *testing.T, b []byte) map[string]*tar.Header {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	out := map[string]*tar.Header{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(tr)
		h.PAXRecords = map[string]string{"body": string(body)}
		out[h.Name] = h
	}
}

// RT-1043a / REQ-RM-1349: the .ipk has the ipkg-build layout opkg reads, root-owned entries,
// the binary and init script executable, and the control file with Require-User.
func TestBuildLayout(t *testing.T) {
	data := []File{{Path: "/usr/sbin/nmbd", Mode: 0o755, Body: []byte("ELF")}, {Path: "/etc/init.d/nmbd", Mode: 0o755, Body: []byte("#!/bin/sh")}}
	p, err := Build(testMeta, data, []File{{Path: "postinst", Mode: 0o755, Body: []byte("#!/bin/sh")}}, time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	outer := untar(t, p.Bytes)
	for _, n := range []string{"./debian-binary", "./data.tar.gz", "./control.tar.gz"} {
		if outer[n] == nil {
			t.Fatalf("missing %s in %v", n, outer)
		}
	}
	if outer["./debian-binary"].PAXRecords["body"] != "2.0\n" {
		t.Fatal("debian-binary is not 2.0")
	}
	checkData(t, untar(t, []byte(outer["./data.tar.gz"].PAXRecords["body"])))
	checkControl(t, untar(t, []byte(outer["./control.tar.gz"].PAXRecords["body"])))
}

func checkData(t *testing.T, inner map[string]*tar.Header) {
	t.Helper()
	for _, n := range []string{"./usr/", "./usr/sbin/", "./etc/init.d/"} {
		if inner[n] == nil || inner[n].Typeflag != tar.TypeDir || inner[n].Mode != 0o755 {
			t.Fatalf("missing folder %s", n)
		}
	}
	if h := inner["./usr/sbin/nmbd"]; h == nil || h.Mode != 0o755 || h.Uid != 0 || h.Gid != 0 {
		t.Fatalf("binary entry wrong: %+v", h)
	}
}

func checkControl(t *testing.T, ctl map[string]*tar.Header) {
	t.Helper()
	c := ctl["./control"].PAXRecords["body"]
	for _, want := range []string{"Package: nmbd\n", "Architecture: mips_24kc\n", "Require-User: nmb=372:nmb=372\n", "Installed-Size: 12\n",
		"Maintainer: NetworkMeasureBox contributors\n", "License: MIT\n"} {
		if !strings.Contains(c, want) {
			t.Fatalf("control lacks %q:\n%s", want, c)
		}
	}
	// RT-1043a3 A3-R34: no personal data (no mail address or person in angle brackets).
	if strings.ContainsAny(c, "@<>") {
		t.Fatalf("control has an address-like field:\n%s", c)
	}
	if ctl["./postinst"] == nil || ctl["./postinst"].Mode != 0o755 {
		t.Fatal("postinst missing or not executable")
	}
}

// The same input gives the same bytes (no time, user or order leaks in).
func TestBuildReproducible(t *testing.T) {
	data := []File{{Path: "/usr/sbin/nmbd", Mode: 0o755, Body: []byte("x")}}
	a, err1 := Build(testMeta, data, nil, time.Unix(5, 0))
	b, err2 := Build(testMeta, data, nil, time.Unix(5, 0))
	if err1 != nil || err2 != nil || !bytes.Equal(a.Bytes, b.Bytes) {
		t.Fatal("two builds differ")
	}
}

// Outside input is checked: metadata by allowed values, paths cannot leave the root.
func TestBuildRefuses(t *testing.T) {
	bad := []struct {
		name string
		m    Meta
		data []File
		ctl  []File
	}{
		{"version with newline", withVersion("1\nPackage: evil"), nil, nil},
		{"arch upper", Meta{Name: "nmbd", Version: "1", Arch: "MIPS", Description: "d"}, nil, nil},
		{"relative path", testMeta, []File{{Path: "usr/x"}}, nil},
		{"dotdot path", testMeta, []File{{Path: "/usr/../../x"}}, nil},
		{"control name", testMeta, nil, []File{{Path: "../x"}}},
		{"description newline", withDesc("a\nPackage: evil"), nil, nil},
		{"description empty", withDesc(""), nil, nil},
		{"depends newline", withDepends("libc\nPackage: evil"), nil, nil},
		{"duplicate path", testMeta, []File{{Path: "/usr/x"}, {Path: "/usr/x"}}, nil},
		{"file over 16 MiB", testMeta, []File{{Path: "/usr/x", Body: make([]byte, maxFileBytes+1)}}, nil},
		{"user", Meta{Name: "nmbd", Version: "1", Arch: "a", RequireUser: "root=0", Description: "d"}, nil, nil},
	}
	for _, c := range bad {
		if _, err := Build(c.m, c.data, c.ctl, time.Unix(0, 0)); err == nil {
			t.Errorf("%s: accepted", c.name)
		}
	}
}

func withVersion(v string) Meta { m := testMeta; m.Version = v; return m }

func withDesc(v string) Meta { m := testMeta; m.Description = v; return m }

func withDepends(v string) Meta { m := testMeta; m.Depends = v; return m }

// parentDirs ends on a relative path too (it used to loop for ever on one).
// parentDirsDeadline bounds parentDirs on relative paths: a loop that never reaches "." or "/"
// fails the test with a message instead of hanging until the go test timeout.
const parentDirsDeadline = 5 * time.Second

func TestParentDirsRelative(t *testing.T) {
	done := make(chan []string, 1)
	go func() { done <- parentDirs([]File{{Path: "a/b/c"}, {Path: "/x/y"}}) }()
	hung := tier.RealDeadline(t, parentDirsDeadline)
	select {
	case got := <-done:
		if strings.Join(got, ",") != "/x,a,a/b" {
			t.Fatalf("parentDirs: %v", got)
		}
	case <-hung.Done():
		t.Fatalf("parentDirs did not return within %s for a relative path (loop does not end at \".\")", parentDirsDeadline)
	}
}

// rawSecret builds a usign secret key file with the given kdf and rounds (valid otherwise).
func rawSecret(k SecretKey, kdf string, rounds uint32) []byte {
	raw := []byte(pkAlg + kdf)
	raw = binary.BigEndian.AppendUint32(raw, rounds)
	raw = append(raw, make([]byte, saltLen)...)
	h := sha512.Sum512(k.Key)
	raw = append(raw, h[:checksumLen]...)
	raw = append(raw, k.KeyNum[:]...)
	raw = append(raw, k.Key...)
	return encodeFile("c", raw)
}

func TestSecretKeyRefusesKdf(t *testing.T) {
	k := throwawayKey(t, 5)
	if _, err := ParseSecretKey(rawSecret(k, kdfAlg, 0)); err != nil {
		t.Fatalf("plain key refused: %v", err)
	}
	if _, err := ParseSecretKey(rawSecret(k, kdfAlg, 16)); err == nil {
		t.Error("key with a passphrase (rounds 16) accepted")
	}
	if _, err := ParseSecretKey(rawSecret(k, "XX", 0)); err == nil {
		t.Error("key with an unknown kdf accepted")
	}
}

// A key file over 4096 bytes is refused even when its content would parse.
func TestKeyFileLimit(t *testing.T) {
	k := throwawayKey(t, 6)
	ok := k.Marshal(strings.Repeat("c", maxKeyFile-200))
	if _, err := ParseSecretKey(ok); err != nil {
		t.Fatalf("key file of %d bytes refused: %v", len(ok), err)
	}
	big := k.Marshal(strings.Repeat("c", maxKeyFile))
	if _, err := ParseSecretKey(big); err == nil {
		t.Errorf("key file of %d bytes accepted", len(big))
	}
}

func TestIndexAndManifest(t *testing.T) {
	p, err := Build(testMeta, []File{{Path: "/usr/sbin/nmbd", Mode: 0o755, Body: []byte("x")}}, nil, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.IndexEntry(), "SHA256sum: "+p.SHA256()+"\n") || !strings.HasSuffix(p.IndexEntry(), "\n\n") {
		t.Fatalf("index entry: %s", p.IndexEntry())
	}
	if !strings.Contains(p.Manifest(), "file nmbd_0.0.0~gabc1234_mips_24kc.ipk\n") {
		t.Fatalf("manifest: %s", p.Manifest())
	}
}

// Key files round trip and signatures verify only for the same key and the same bytes.
func TestSignVerify(t *testing.T) {
	k := throwawayKey(t, 7)
	k2, err := ParseSecretKey(k.Marshal("test"))
	if err != nil {
		t.Fatal(err)
	}
	pub, err := ParsePublicKey(k2.Public().Marshal("test"))
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("nmb-ipk-manifest 1\n")
	sig := k2.Sign(msg)
	if err := pub.Verify(msg, sig); err != nil {
		t.Fatal(err)
	}
	if pub.Verify([]byte("nmb-ipk-manifest 2\n"), sig) == nil {
		t.Fatal("changed message verified")
	}
	renamed := pub
	renamed.KeyNum[0] ^= 1
	if renamed.Verify(msg, sig) == nil {
		t.Fatal("signature accepted under another key number")
	}
	other := throwawayKey(t, 8).Public()
	if other.Verify(msg, sig) == nil {
		t.Fatal("other key verified")
	}
	other.KeyNum = pub.KeyNum
	if other.Verify(msg, sig) == nil {
		t.Fatal("other key with the same key number verified")
	}
}

func TestParseRefuses(t *testing.T) {
	k := throwawayKey(t, 3).Marshal("c")
	bad := map[string][]byte{
		"no comment":  bytes.TrimPrefix(k, []byte("untrusted comment: c\n")),
		"bad base64":  []byte("untrusted comment: c\n!!!\n"),
		"bad length":  []byte("untrusted comment: c\nRWQ=\n"),
		"three lines": append(append([]byte{}, k...), "x\n"...),
	}
	for name, b := range bad {
		if _, err := ParseSecretKey(b); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	lines := strings.Split(string(k), "\n")
	raw := []byte(lines[1])
	raw[len(raw)-3] ^= 1 // flip a key bit: the checksum no longer matches
	if _, err := ParseSecretKey([]byte(lines[0] + "\n" + string(raw) + "\n")); err == nil {
		t.Error("corrupted key accepted")
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte("untrusted comment: c\nRWQ=\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		_, _ = ParseSecretKey(b)
		_, _ = ParsePublicKey(b)
		_ = PublicKey{Key: make([]byte, 32)}.Verify(nil, b)
	})
}

// The CLI end to end: build, sign the manifest and the index, verify; a changed .ipk fails.
func TestCLI(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	mustMkdir(t, out, filepath.Join(dir, "files/etc"), filepath.Join(dir, "control"))
	mustWrite(t, filepath.Join(dir, "bin"), "ELF", 0o755)
	mustWrite(t, filepath.Join(dir, "files/etc/x.json"), "{}", 0o644)
	mustWrite(t, filepath.Join(dir, "control/postinst"), "#!/bin/sh", 0o755)
	k := throwawayKey(t, 9)
	mustWrite(t, filepath.Join(dir, "k.sec"), string(k.Marshal("throwaway")), 0o600)
	mustWrite(t, filepath.Join(dir, "k.pub"), string(k.Public().Marshal("throwaway")), 0o644)
	var so, se bytes.Buffer
	args := []string{"build", "-bin", filepath.Join(dir, "bin"), "-files", filepath.Join(dir, "files"), "-control", filepath.Join(dir, "control"),
		"-version", "1.0", "-arch", "mips_24kc", "-mtime", "0", "-out", out}
	if rc := run(args, &so, &se); rc != 0 {
		t.Fatalf("build rc %d: %s", rc, se.String())
	}
	ipk, err := os.ReadFile(filepath.Join(out, "nmbd_1.0_mips_24kc.ipk")) // #nosec G304 -- the test's own temporary folder
	if err != nil {
		t.Fatal(err)
	}
	data := untar(t, []byte(untar(t, ipk)["./data.tar.gz"].PAXRecords["body"]))
	if data["./etc/x.json"] == nil || data["./etc/x.json"].Mode != 0o644 || data["./usr/sbin/nmbd"].Mode != 0o755 {
		t.Fatalf("data modes wrong: %+v", data)
	}
	ctl := untar(t, []byte(untar(t, ipk)["./control.tar.gz"].PAXRecords["body"]))
	if ctl["./postinst"] == nil || ctl["./postinst"].Mode != 0o755 {
		t.Fatal("postinst from the control folder is not executable")
	}
	man := filepath.Join(out, "nmbd_1.0_mips_24kc.ipk.manifest")
	if rc := run([]string{"sign", "-key", filepath.Join(dir, "k.sec"), "-in", man, "-out", man + ".sig"}, &so, &se); rc != 0 {
		t.Fatalf("sign rc %d: %s", rc, se.String())
	}
	if rc := run([]string{"verify", "-pub", filepath.Join(dir, "k.pub"), "-in", man, "-sig", man + ".sig"}, &so, &se); rc != 0 {
		t.Fatalf("verify rc %d: %s", rc, se.String())
	}
	mustWrite(t, man, "nmb-ipk-manifest 1\nfile other\n", 0o644)
	if rc := run([]string{"verify", "-pub", filepath.Join(dir, "k.pub"), "-in", man, "-sig", man + ".sig"}, &so, &se); rc != 1 {
		t.Fatalf("changed manifest: rc %d", rc)
	}
	if rc := run([]string{"nope"}, &so, &se); rc != 2 {
		t.Fatalf("unknown command rc %d", rc)
	}
}

func mustMkdir(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
}

func mustWrite(t *testing.T, p, s string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), mode); err != nil {
		t.Fatal(err)
	}
}

// The sizes written out in sign.go are crypto/ed25519's.
func TestEd25519Sizes(t *testing.T) {
	if edPrivateKeySize != ed25519.PrivateKeySize || edPublicKeySize != ed25519.PublicKeySize || edSignatureSize != ed25519.SignatureSize {
		t.Fatalf("Ed25519 sizes %d/%d/%d, crypto/ed25519 %d/%d/%d", edPrivateKeySize, edPublicKeySize, edSignatureSize,
			ed25519.PrivateKeySize, ed25519.PublicKeySize, ed25519.SignatureSize)
	}
}

// RT-1043b1, second check finding 6: the builder refuses every link in its input, wherever it
// points: a link to a file below the files folder, a link to a file outside it, a link to a
// folder, a dangling link, a link in the control folder, and a link in the place of the binary,
// of the files folder or of the control folder. Nothing is written for a refused input.
// Planted: the check of the entry type removed from readTree; the two Lstat checks removed.
// (A pipe or a device below the files folder is refused by the same check of the entry type;
// router:probes is shown a planted pipe.)
func TestBuildRefusesLinks(t *testing.T) {
	for name, plant := range linkPlants() {
		dir := t.TempDir()
		out := filepath.Join(dir, "out")
		mustMkdir(t, out, filepath.Join(dir, "files/etc"), filepath.Join(dir, "control"))
		mustWrite(t, filepath.Join(dir, "bin"), "ELF", 0o755)
		mustWrite(t, filepath.Join(dir, "files/etc/x.json"), "{}", 0o644)
		mustWrite(t, filepath.Join(dir, "control/postinst"), "#!/bin/sh", 0o755)
		if err := plant(dir); err != nil {
			t.Fatal(err)
		}
		var so, se bytes.Buffer
		rc := run([]string{"build", "-bin", filepath.Join(dir, "bin"), "-files", filepath.Join(dir, "files"), "-control", filepath.Join(dir, "control"),
			"-version", "1.0", "-arch", "mips_24kc", "-mtime", "0", "-out", out}, &so, &se)
		written, err := os.ReadDir(out)
		if err != nil {
			t.Fatal(err)
		}
		if name == "nothing" {
			if rc != 0 || len(written) != 3 {
				t.Errorf("the input without a link: rc %d, %d files written: %s", rc, len(written), se.String())
			}
			continue
		}
		if rc != 1 || len(written) != 0 || so.Len() != 0 {
			t.Errorf("%s: rc %d, %d files written, stdout %q, stderr %q; want a refusal and nothing written", name, rc, len(written), so.String(), se.String())
		}
	}
}

// linkPlants: what is put into the input folder of a build, by name; "nothing" is the control.
func linkPlants() map[string]func(dir string) error {
	return map[string]func(dir string) error{
		"a link to a file": func(dir string) error { return os.Symlink("x.json", filepath.Join(dir, "files/etc/y.json")) },
		"a link to a file outside": func(dir string) error {
			return os.Symlink(filepath.Join(dir, "bin"), filepath.Join(dir, "files/etc/nmbd"))
		},
		"a link to a folder": func(dir string) error { return os.Symlink("etc", filepath.Join(dir, "files/etc2")) },
		"a dangling link":    func(dir string) error { return os.Symlink("nothing", filepath.Join(dir, "files/etc/gone")) },
		"a link in control":  func(dir string) error { return os.Symlink("postinst", filepath.Join(dir, "control/prerm")) },
		"a link as the binary": func(dir string) error {
			if err := os.Rename(filepath.Join(dir, "bin"), filepath.Join(dir, "real")); err != nil {
				return err
			}
			return os.Symlink("real", filepath.Join(dir, "bin"))
		},
		"a link as the files folder": func(dir string) error {
			if err := os.Rename(filepath.Join(dir, "files"), filepath.Join(dir, "real-files")); err != nil {
				return err
			}
			return os.Symlink("real-files", filepath.Join(dir, "files"))
		},
		"a link as the control folder": func(dir string) error {
			if err := os.Rename(filepath.Join(dir, "control"), filepath.Join(dir, "real-control")); err != nil {
				return err
			}
			return os.Symlink("real-control", filepath.Join(dir, "control"))
		},
		"nothing": func(string) error { return nil },
	}
}
