package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// The tests of the strict package reader (rechecks n1 and n1b of RT-1043b2a). Every hostile
// package here starts as the writer's own archive of a good program and gets one more member
// before the end mark, so that only that member decides.

// strictTime is the one time of the test archives.
func strictTime() time.Time { return time.Unix(1, 0) }

const endMark = 1024 // the two zero blocks that end a tar stream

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

// writerTar is the writer's own tar stream of the files, with members (raw bytes of further
// members) put in before the end mark.
func writerTar(t *testing.T, dirs bool, files []File, members ...[]byte) []byte {
	t.Helper()
	raw, err := tarOf(files, strictTime(), dirs)
	if err != nil {
		t.Fatal(err)
	}
	raw = raw[:len(raw)-endMark]
	for _, m := range members {
		raw = append(raw, m...)
	}
	return append(raw, make([]byte, endMark)...)
}

func gz(t *testing.T, parts ...[]byte) []byte {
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

// dataOf is a data archive: the good program as the writer packs it, then the members.
func dataOf(t *testing.T, good []byte, members ...[]byte) []byte {
	t.Helper()
	return gz(t, writerTar(t, true, []File{{Path: binPath, Mode: 0o755, Body: good}}, members...))
}

// ipkOf is a package around a data archive, with the two other files a package has, then the
// members.
func ipkOf(t *testing.T, data []byte, members ...[]byte) []byte {
	t.Helper()
	ctl, err := tarGz([]File{{Path: "control", Mode: 0o644, Body: []byte("Package: nmbd\n")}}, strictTime(), false)
	if err != nil {
		t.Fatal(err)
	}
	outer := []File{{Path: "debian-binary", Mode: 0o644, Body: []byte("2.0\n")}, {Path: "data.tar.gz", Mode: 0o644, Body: data},
		{Path: "control.tar.gz", Mode: 0o644, Body: ctl}}
	return gz(t, writerTar(t, false, outer, members...))
}

// goMember is one member as Go's tar writer writes the header h (name, type, format and all
// other fields as given), without an end mark.
func goMember(t *testing.T, h tar.Header, body []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	h.Size = int64(len(body))
	if err := tw.WriteHeader(&h); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Flush(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// like is the header the product's writer fills for a member (writeEntry), with the name,
// the type and the mode given: only what a case changes afterwards differs from the writer.
func like(name string, kind byte) tar.Header {
	return tar.Header{Typeflag: kind, Name: name, Mode: 0o755, ModTime: strictTime(), Uname: "root", Gname: "root", Format: tar.FormatGNU}
}

// named is a regular file under any name, in every other byte as the writer writes it.
func named(t *testing.T, name string, body []byte) []byte {
	t.Helper()
	return goMember(t, like(name, tar.TypeReg), body)
}

// Offsets of a tar header block (POSIX ustar; the v7 header ends before the magic).
const (
	offMode, offSize, offMtime, offSum, offType = 100, 124, 136, 148, 156
	offMagic, offUname, offGname, offPrefix     = 257, 265, 297, 345
)

// rawMember is a member whose 512-byte header is written field by field, for what no tar
// writer writes: magic is the 8 bytes of magic and version ("" for a v7 header), prefix the
// bytes of the prefix field (ustar: 155 bytes at 345; star: 131 of them).
func rawMember(name string, kind byte, magic, prefix string, body []byte) []byte {
	var b [512]byte
	copy(b[:100], name)
	copy(b[offMode:], "0000755\x00")
	copy(b[108:], "0000000\x000000000\x00")
	copy(b[offSize:], fmt.Sprintf("%011o\x00", len(body)))
	copy(b[offMtime:], "00000000001\x00")
	b[offType] = kind
	copy(b[offMagic:], magic)
	if magic != "" {
		copy(b[offUname:], "root")
		copy(b[offGname:], "root")
	}
	copy(b[offPrefix:], prefix)
	copy(b[offSum:], "        ")
	sum := 0
	for _, c := range b {
		sum += int(c)
	}
	copy(b[offSum:], fmt.Sprintf("%06o\x00 ", sum))
	out := append(b[:], body...)
	return append(out, make([]byte, (512-len(body)%512)%512)...)
}

const (
	magicGNU   = "ustar  \x00"
	magicUstar = "ustar\x0000"
)

type strictCase struct {
	name string
	pkg  []byte
	want string // part of the reason
}

const (
	whyName   = "not ./ and a clean relative path"
	whyFormat = "not in the GNU format"
	whyBytes  = "not what ipktool build writes"
	whyStream = "follow the gzip stream"
)

// spellingCases (recheck n1): a second program under another spelling of the path, a second
// data archive, a second stream, links.
func spellingCases(t *testing.T, good, bad []byte) []strictCase {
	badData := dataOf(t, bad)
	link := func(name, to string, kind byte) []byte {
		h := like(name, kind)
		h.Linkname = to
		return goMember(t, h, nil)
	}
	return []strictCase{
		{"alias with a dot segment", ipkOf(t, dataOf(t, good, named(t, "./usr/sbin/./nmbd", bad))), whyName},
		{"alias with two slashes", ipkOf(t, dataOf(t, good, named(t, ".//usr/sbin/nmbd", bad))), whyName},
		{"alias through ..", ipkOf(t, dataOf(t, good, named(t, "./usr/sbin/../sbin/nmbd", bad))), whyName},
		{"alias as an absolute name", ipkOf(t, dataOf(t, good, named(t, "/usr/sbin/nmbd", bad))), whyName},
		{"second data archive under another spelling", ipkOf(t, dataOf(t, good), named(t, ".//data.tar.gz", badData)), whyName},
		{"second gzip stream in the data archive", ipkOf(t, append(dataOf(t, good), badData...)), whyStream},
		{"the bare spelling beside the dotted one", ipkOf(t, dataOf(t, good, named(t, "usr/sbin/nmbd", bad))), whyName},
		{"second data archive under the bare spelling", ipkOf(t, dataOf(t, good), named(t, "data.tar.gz", badData)), whyName},
		{"second data archive under the same name", ipkOf(t, dataOf(t, good), named(t, "./data.tar.gz", badData)), "twice"},
		{"a name that leaves the archive", ipkOf(t, dataOf(t, good, named(t, "./../usr/sbin/nmbd", bad))), whyName},
		{"second gzip stream in the package", append(ipkOf(t, dataOf(t, good)), ipkOf(t, badData)...), whyStream},
		{"bytes after the package", append(ipkOf(t, dataOf(t, good)), 'x'), whyStream},
		{"the program twice under one name", ipkOf(t, dataOf(t, good, named(t, "./usr/sbin/nmbd", bad))), "twice"},
		{"the program as a symbolic link", ipkOf(t, gz(t, writerTar(t, true, []File{{Path: "/usr/sbin/big", Mode: 0o755, Body: bad}}, link("./usr/sbin/nmbd", "big", tar.TypeSymlink)))), "not a regular file or a folder"},
		{"a hard link over the good program", ipkOf(t, dataOf(t, good, named(t, "./usr/sbin/big", bad), link("./usr/sbin/nmbd", "./usr/sbin/big", tar.TypeLink))), "not a regular file or a folder"},
		{"the program's folder as a link", ipkOf(t, dataOf(t, good, link("./usr/sbin", "../opt", tar.TypeSymlink), named(t, "./opt/nmbd", bad))), "not a regular file or a folder"},
		{"a regular file where the program's folder is", ipkOf(t, dataOf(t, good, named(t, "./usr/sbin", bad))), "is not a folder"},
		{"no program", ipkOf(t, gz(t, writerTar(t, true, []File{{Path: "/usr/sbin/other", Mode: 0o755, Body: good}}))), "no /usr/sbin/nmbd"},
	}
}

// headerCases (recheck n1b): a second program in a header that two readers read differently.
// Go's reader sees "./nmbd" in the first four; the image's opkg joins the prefix field and
// installs usr/sbin/nmbd.
func headerCases(t *testing.T, good, bad []byte) []strictCase {
	ustar := like("./usr/sbin/other", tar.TypeReg)
	ustar.Format = tar.FormatUSTAR
	pax := like("./usr/sbin/other", tar.TypeReg)
	pax.Format, pax.PAXRecords = tar.FormatPAX, map[string]string{"comment": "x"}
	paxPath := append(rawMember("./PaxHeaders/x", tar.TypeXHeader, magicUstar, "", []byte("24 path=./usr/sbin/nmbd\n")),
		rawMember("./harmless", tar.TypeReg, magicUstar, "", bad)...)
	longName := append(rawMember("././@LongLink", tar.TypeGNULongName, magicGNU, "", []byte("./usr/sbin/nmbd\x00")),
		rawMember("./harmless", tar.TypeReg, magicGNU, "", bad)...)
	return []strictCase{
		{"v7 header (no magic) with a prefix", ipkOf(t, dataOf(t, good, rawMember("./nmbd", tar.TypeReg, "", "./usr/sbin", bad))), whyFormat},
		{"v7 header with a prefix, type NUL", ipkOf(t, dataOf(t, good, rawMember("./nmbd", 0, "", "./usr/sbin", bad))), "not"},
		{"star header with a prefix", ipkOf(t, dataOf(t, good, rawMember("./nmbd", tar.TypeReg, magicUstar, "./usr/sbin"+strings.Repeat("\x00", 153)+"tar\x00", bad))), "not"},
		{"ustar header with a prefix", ipkOf(t, dataOf(t, good, rawMember("nmbd", tar.TypeReg, magicUstar, "./usr/sbin", bad))), whyFormat},
		{"GNU magic with a prefix", ipkOf(t, dataOf(t, good, rawMember("./nmbd", tar.TypeReg, magicGNU, "./usr/sbin", bad))), whyFormat},
		{"the data archive behind a prefix in the package", ipkOf(t, dataOf(t, good), rawMember("./tar.gz", tar.TypeReg, magicGNU, "./data", dataOf(t, bad))), whyFormat},
		{"a member in the ustar format", ipkOf(t, dataOf(t, good, goMember(t, ustar, bad))), whyFormat},
		{"a member in the PAX format", ipkOf(t, dataOf(t, good, goMember(t, pax, bad))), whyFormat},
		{"a PAX record that renames the next member to the program", ipkOf(t, dataOf(t, good, paxPath)), "not"},
		{"a GNU long name that renames the next member to the program", ipkOf(t, dataOf(t, good, longName)), "twice"},
		{"a GNU sparse member", ipkOf(t, dataOf(t, good, rawMember("./usr/sbin/nmbd", tar.TypeGNUSparse, magicGNU, "", bad))), ""},
		{"a contiguous-file member named as the program", ipkOf(t, dataOf(t, good, rawMember("./usr/sbin/nmbd", tar.TypeCont, magicGNU, "", bad))), ""},
		{"the root folder ./ as a member", ipkOf(t, dataOf(t, good, goMember(t, like("./", tar.TypeDir), nil))), whyName},
	}
}

// writerOnlyCases: archives a tar reader has no complaint about, with one program only, that
// are still not the writer's bytes. Only the comparison refuses them.
func writerOnlyCases(t *testing.T, good []byte) []strictCase {
	file := []File{{Path: binPath, Mode: 0o755, Body: good}}
	with := func(change func(*tar.Header)) []byte {
		h := like("./usr/sbin/other", tar.TypeReg)
		change(&h)
		return ipkOf(t, dataOf(t, good, goMember(t, h, []byte("x"))))
	}
	noDirs, err := tarOf(file, strictTime(), false)
	if err != nil {
		t.Fatal(err)
	}
	return []strictCase{
		{"another user name in a header", with(func(h *tar.Header) { h.Uname = "nobody" }), whyBytes},
		{"another owner in a header", with(func(h *tar.Header) { h.Uid = 1000 }), whyBytes},
		{"another time on a later member", with(func(h *tar.Header) { h.ModTime = time.Unix(2, 0) }), whyBytes},
		{"a device number in a header", with(func(h *tar.Header) { h.Devmajor = 1 }), whyBytes},
		{"the folders of the program missing", ipkOf(t, gz(t, noDirs)), whyBytes},
		{"a folder the files do not need", ipkOf(t, dataOf(t, good, goMember(t, like("./opt/", tar.TypeDir), nil))), whyBytes},
		{"zero padding to a 10 KiB record behind the end mark", ipkOf(t, gz(t, writerTar(t, true, file), make([]byte, 4096))), whyBytes},
		{"a second archive behind the end mark", ipkOf(t, gz(t, writerTar(t, true, file), writerTar(t, true, file))), whyBytes},
		{"a setuid mode on a file", with(func(h *tar.Header) { h.Mode = 0o4755 }), "mode"},
	}
}

// Rechecks n1 and n1b of RT-1043b2a: the rule measured the member Go's reader calls
// ./usr/sbin/nmbd and read past everything else, so a package with a good program first and
// the program of the device fault second passed when the second lay under another spelling,
// in another archive or stream, or in a header that the image's opkg reads differently than
// Go does (a prefix field without the ustar magic). Each such package is refused, with the
// reason named; the writer's own package of the good program passes and gives that program.
func TestProgramOfIpkOnlyTheWritersBytes(t *testing.T) {
	good, bad := twoPrograms(t)
	if got, err := ProgramOfIpk(ipkOf(t, dataOf(t, good))); err != nil || !bytes.Equal(got, good) {
		t.Fatalf("the writer's own package: %v", err)
	}
	// A further file, written as the writer writes it, is no refusal: the cases below fail
	// for what they change, not for having a second member.
	if _, err := ProgramOfIpk(ipkOf(t, gz(t, writerTar(t, true, []File{{Path: binPath, Mode: 0o755, Body: good}, {Path: "/usr/sbin/other", Mode: 0o644, Body: bad}})))); err != nil {
		t.Fatalf("the writer's package with a second file: %v", err)
	}
	cases := append(append(spellingCases(t, good, bad), headerCases(t, good, bad)...), writerOnlyCases(t, good)...)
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

// The command's exit code: 1 (a refusal, not a usage error and not 0) with a reason on its
// error stream for the packages of both rechecks, 0 for the writer's own package and for the
// one "ipktool build" makes.
func TestMemSizeOfPackageRefusesOtherBytes(t *testing.T) {
	good, bad := twoPrograms(t)
	prog := t.TempDir() + "/prog"
	if err := os.WriteFile(prog, good, 0o600); err != nil {
		t.Fatal(err)
	}
	built, err := os.ReadFile(ipkWith(t, prog)) // #nosec G304 -- the test's own throwaway file
	if err != nil {
		t.Fatal(err)
	}
	pkgs := map[string][]byte{"good: the writer's own": ipkOf(t, dataOf(t, good)), "good: built": built,
		"the bad program alone": ipkOf(t, dataOf(t, bad)), "not a gzip file": []byte("not a package")}
	for _, c := range append(spellingCases(t, good, bad)[:6], headerCases(t, good, bad)...) {
		pkgs[c.name] = c.pkg
	}
	for name, pkg := range pkgs {
		file := t.TempDir() + "/p.ipk"
		if err := os.WriteFile(file, pkg, 0o600); err != nil {
			t.Fatal(err)
		}
		want := exitFail
		if strings.HasPrefix(name, "good") {
			want = exitOK
		}
		var out, errb strings.Builder
		if rc := run([]string{"memsize", "-ipk", file}, &out, &errb); rc != want || (want == exitFail && errb.Len() == 0) {
			t.Errorf("%s: rc %d, want %d; err %q", name, rc, want, errb.String())
		}
	}
}
