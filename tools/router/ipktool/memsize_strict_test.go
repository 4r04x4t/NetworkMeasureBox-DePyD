package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"strings"
	"testing"
	"time"
)

// member is one entry of a hand-made archive: any name, any type.
type member struct {
	name string
	kind byte // tar.TypeReg, TypeDir, TypeSymlink, TypeLink
	body []byte
	link string
}

func reg(name string, body []byte) member { return member{name: name, kind: tar.TypeReg, body: body} }

// rawTarGz writes the members exactly as named (tarGz of the product cannot write a wrong name).
func rawTarGz(t *testing.T, members ...member) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, m := range members {
		h := &tar.Header{Typeflag: m.kind, Name: m.name, Mode: 0o755, Size: int64(len(m.body)), Linkname: m.link,
			ModTime: time.Unix(1, 0), Format: tar.FormatGNU}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(m.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// rawIpk is a package around a data archive, with the two other members a package has.
func rawIpk(t *testing.T, data []byte, more ...member) []byte {
	t.Helper()
	outer := []member{reg("./debian-binary", []byte("2.0\n")), reg("./data.tar.gz", data), reg("./control.tar.gz", rawTarGz(t, reg("./control", []byte("Package: nmbd\n"))))}
	return rawTarGz(t, append(outer, more...)...)
}

// The independent recheck of RT-1043b2a (n1): the rule measured the member named exactly
// ./usr/sbin/nmbd and read past everything else, so a package with a good program first and
// the program of the device fault second, under another spelling of the same path, behind a
// second data archive, or in a second gzip stream, passed. Each such package is refused now,
// with the reason named; the good program alone still passes and is the one returned.
func TestProgramOfIpkOneProgramOneSpelling(t *testing.T) {
	good, bad := twoPrograms(t)
	g := reg("./usr/sbin/nmbd", good)
	badData := rawTarGz(t, reg("./usr/sbin/nmbd", bad))
	if got, err := ProgramOfIpk(rawIpk(t, rawTarGz(t, member{name: "./usr/", kind: tar.TypeDir}, member{name: "./usr/sbin/", kind: tar.TypeDir}, g))); err != nil || !bytes.Equal(got, good) {
		t.Fatalf("the good package: %v", err)
	}
	cases := []struct {
		name string
		pkg  []byte
		want string // part of the reason
	}{
		{"alias with a dot segment", rawIpk(t, rawTarGz(t, g, reg("./usr/sbin/./nmbd", bad))), "not ./ and a clean relative path"},
		{"alias with two slashes", rawIpk(t, rawTarGz(t, g, reg(".//usr/sbin/nmbd", bad))), "not ./ and a clean relative path"},
		{"alias through ..", rawIpk(t, rawTarGz(t, g, reg("./usr/sbin/../sbin/nmbd", bad))), "not ./ and a clean relative path"},
		{"alias as an absolute name", rawIpk(t, rawTarGz(t, g, reg("/usr/sbin/nmbd", bad))), "not ./ and a clean relative path"},
		{"second data archive under another spelling", rawIpk(t, rawTarGz(t, g), reg(".//data.tar.gz", badData)), "not ./ and a clean relative path"},
		{"second gzip stream in the data archive", rawIpk(t, append(rawTarGz(t, g), badData...)), "follow the gzip stream"},
		// the same kinds, in forms the six do not have
		{"alias first, the good program second", rawIpk(t, rawTarGz(t, reg("./usr//sbin/nmbd", bad), g)), "not ./ and a clean relative path"},
		{"the bare spelling beside the dotted one", rawIpk(t, rawTarGz(t, g, reg("usr/sbin/nmbd", bad))), "not ./ and a clean relative path"},
		{"second data archive under the bare spelling", rawIpk(t, rawTarGz(t, g), reg("data.tar.gz", badData)), "not ./ and a clean relative path"},
		{"second data archive under the same name", rawIpk(t, rawTarGz(t, g), reg("./data.tar.gz", badData)), "twice"},
		{"a name that leaves the archive", rawIpk(t, rawTarGz(t, g, reg("./../usr/sbin/nmbd", bad))), "not ./ and a clean relative path"},
		{"a folder without its slash", rawIpk(t, rawTarGz(t, member{name: "./usr", kind: tar.TypeDir}, g)), "slash at its end"},
		{"second gzip stream in the package", append(rawIpk(t, rawTarGz(t, g)), rawIpk(t, badData)...), "follow the gzip stream"},
		{"bytes after the package", append(rawIpk(t, rawTarGz(t, g)), 'x'), "follow the gzip stream"},
		{"a second archive behind the end mark, in one stream", rawIpk(t, gzipOf(t, gunzip(t, rawTarGz(t, g)), gunzip(t, badData))), "data follows the end mark"},
		{"the program as a symbolic link", rawIpk(t, rawTarGz(t, reg("./usr/sbin/big", bad), member{name: "./usr/sbin/nmbd", kind: tar.TypeSymlink, link: "big"})), "not a regular file"},
		{"a hard link over the good program", rawIpk(t, rawTarGz(t, g, reg("./usr/sbin/big", bad), member{name: "./usr/sbin/nmbd", kind: tar.TypeLink, link: "./usr/sbin/big"})), "twice or is not a regular file"},
		{"the program's folder as a link", rawIpk(t, rawTarGz(t, member{name: "./usr/sbin", kind: tar.TypeSymlink, link: "../opt"}, reg("./opt/nmbd", bad))), "is not a folder"},
		{"the program's folder as a link, the good program beside it", rawIpk(t, rawTarGz(t, g, member{name: "./usr/sbin", kind: tar.TypeSymlink, link: "../opt"}, reg("./opt/nmbd", bad))), "is not a folder"},
		{"the program twice under one name", rawIpk(t, rawTarGz(t, g, reg("./usr/sbin/nmbd", bad))), "twice"},
		{"no program", rawIpk(t, rawTarGz(t, reg("./usr/sbin/other", good))), "no /usr/sbin/nmbd"},
	}
	for _, c := range cases {
		got, err := ProgramOfIpk(c.pkg)
		if err == nil {
			t.Errorf("%s: accepted (the program of the device fault returned: %v)", c.name, bytes.Equal(got, bad))
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: refused with %q, want the reason %q", c.name, err, c.want)
		}
	}
}

// twoPrograms: the program that passes the rule (the fixed nmbd's LOAD lines) and the one of
// the device fault.
func twoPrograms(t *testing.T) (good, bad []byte) {
	t.Helper()
	fixed := append([]LoadSegment{}, faultSegments...)
	fixed[2].MemSiz = 0x31d30
	var out [2][]byte
	for i, segs := range [][]LoadSegment{fixed, faultSegments} {
		b, err := os.ReadFile(elfFile(t, segs)) // #nosec G304 -- the test's own throwaway file
		if err != nil {
			t.Fatal(err)
		}
		out[i] = b
	}
	return out[0], out[1]
}

func gunzip(t *testing.T, b []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, err := out.ReadFrom(zr); err != nil { // #nosec G110 -- the test's own small archive
		t.Fatal(err)
	}
	return out.Bytes()
}

// gzipOf is one gzip stream over the parts, one after the other.
func gzipOf(t *testing.T, parts ...[]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	for _, p := range parts {
		if _, err := zw.Write(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// The command's exit code for the six packages of the recheck is 1 (a refusal, not a usage
// error and not 0), and the reason is on its error stream.
func TestMemSizeOfPackageRefusesAliases(t *testing.T) {
	good, bad := twoPrograms(t)
	g := reg("./usr/sbin/nmbd", good)
	badData := rawTarGz(t, reg("./usr/sbin/nmbd", bad))
	pkgs := map[string][]byte{
		"dot segment":     rawIpk(t, rawTarGz(t, g, reg("./usr/sbin/./nmbd", bad))),
		"two slashes":     rawIpk(t, rawTarGz(t, g, reg(".//usr/sbin/nmbd", bad))),
		"through ..":      rawIpk(t, rawTarGz(t, g, reg("./usr/sbin/../sbin/nmbd", bad))),
		"absolute":        rawIpk(t, rawTarGz(t, g, reg("/usr/sbin/nmbd", bad))),
		"data alias":      rawIpk(t, rawTarGz(t, g), reg(".//data.tar.gz", badData)),
		"second stream":   rawIpk(t, append(rawTarGz(t, g), badData...)),
		"the good one":    rawIpk(t, rawTarGz(t, g)),
		"the bad one":     rawIpk(t, badData),
		"good, built":     nil, // filled below: the package "ipktool build" makes
		"not a gzip file": []byte("not a package"),
	}
	prog := t.TempDir() + "/prog"
	if err := os.WriteFile(prog, good, 0o600); err != nil {
		t.Fatal(err)
	}
	built, err := os.ReadFile(ipkWith(t, prog)) // #nosec G304 -- the test's own throwaway file
	if err != nil {
		t.Fatal(err)
	}
	pkgs["good, built"] = built
	for name, pkg := range pkgs {
		file := t.TempDir() + "/p.ipk"
		if err := os.WriteFile(file, pkg, 0o600); err != nil {
			t.Fatal(err)
		}
		want := exitFail
		if strings.HasPrefix(name, "the good") || strings.HasPrefix(name, "good") {
			want = exitOK
		}
		var out, errb strings.Builder
		if rc := run([]string{"memsize", "-ipk", file}, &out, &errb); rc != want || (want == exitFail && errb.Len() == 0) {
			t.Errorf("%s: rc %d, want %d; err %q", name, rc, want, errb.String())
		}
	}
}
