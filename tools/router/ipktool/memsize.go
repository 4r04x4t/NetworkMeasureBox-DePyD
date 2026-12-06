package main

// ipktool memsize -in ELF | -ipk PACKAGE [-max-writable BYTES] [-max-load BYTES] [-max-sum BYTES]
// (package RT-1043b2a, router:mem and the image recipe): the memory the kernel must map to
// start a program, read from the LOAD lines of its program header. A file size says nothing
// about it: a zero-filled array costs no byte of the file and the whole of its size as memory
// (MemSiz above FileSiz). The nmbd of RT-1043b2 was 4.3 MB as a file and had a writable
// segment of 33 MB, which the 32 MiB router refused to map (docs/briefs/RT-1043b2a-notes.md).
// With -ipk the program is usr/sbin/nmbd of the package's data archive: the image recipe asks
// about the very package it builds from, so a package made before this rule cannot pass.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"debug/elf"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// The router's budget, the default of the three flags and the only place it is written
// (tools/router/memory.sh and tools/router/imagebuilder.sh both ask without flags). What
// bounds it: the TL-WR1043ND v1 has 24.9 MB for Linux and about 8 MB free when idle; with
// vm.overcommit_memory=0 the kernel refuses a mapping it cannot back, and the writable
// segment is memory that is never given back to the page cache.
//
//	writable  measured 2026-11-21, go1.27.4, linux/mips softfloat, -tags router: 204,080 B
//	          (68,928 B of it in the file; the rest is the runtime's own zero-filled state; a
//	          program that only prints a line has 169,908 B). Budget: that plus 10 %, rounded
//	          up to 64 KiB, as router:size does it. It is 1 % of the board's RAM and 1/128 of
//	          the array that caused the fault, so a new table of 60 KiB already fails.
//	load      no segment above the stripped file budget of router:size (5,570,560 B since
//	          2026-11-24: measured 5,046,463 B on int/2 26e44df with M-01, SPD-1, M-09a and
//	          M-04a, plus 10 %, rounded up to 64 KiB; it was 4,784,128): a read-only segment
//	          is file content, so above it something is zero-filled. Since 2026-12-06 (RTFINAL,
//	          RTGAPS + RTHTTPS + RTMEM merged) it is router:size's stripped budget, 6,029,312 B:
//	          measured 5,963,967 B stripped; the sum 6,026,324 B (writable 222,472 B memsiz).
//	sum       the two together: every file byte mapped and the writable budget on top
//	          (6,291,456 since 2026-12-06, 25 % of the board's 24.9 MB; the read-only part is page cache the
//	          kernel can drop, the writable part, unchanged, is not).
//
// Raise one only with a new measurement and its reason here.
const (
	routerMaxWritable = 262144
	routerMaxLoad     = 6029312
	routerMaxSum      = 6291456
	// maxPackageBytes bounds what is read of a package and of the program in it.
	maxPackageBytes = 64 << 20
	ipkDataName     = "data.tar.gz"
)

// LoadSegment is one PT_LOAD line.
type LoadSegment struct {
	FileSiz, MemSiz uint64
	Writable        bool
}

// MemBudget is the rule: no writable segment above Writable, no segment above Load, and all of
// them together at most Sum.
type MemBudget struct {
	Writable, Load, Sum uint64
}

// LoadSegments takes the PT_LOAD lines of a program header table.
func LoadSegments(progs []*elf.Prog) []LoadSegment {
	var out []LoadSegment
	for _, p := range progs {
		if p.Type != elf.PT_LOAD {
			continue
		}
		out = append(out, LoadSegment{FileSiz: p.Filesz, MemSiz: p.Memsz, Writable: p.Flags&elf.PF_W != 0})
	}
	return out
}

// SumMem is the memory of all segments; a sum that does not fit 64 bits is the largest value,
// which no budget allows.
func SumMem(segs []LoadSegment) uint64 {
	var sum uint64
	for _, s := range segs {
		if s.MemSiz > math.MaxUint64-sum {
			return math.MaxUint64
		}
		sum += s.MemSiz
	}
	return sum
}

// Check applies the budget; a program without a LOAD line is refused (nothing was measured).
func (b MemBudget) Check(segs []LoadSegment) error {
	if len(segs) == 0 {
		return errors.New("no LOAD segment: not a program the kernel can start")
	}
	for i, s := range segs {
		switch {
		case s.Writable && s.MemSiz > b.Writable:
			return fmt.Errorf("LOAD segment %d (writable) needs %d bytes of memory, over the budget %d", i, s.MemSiz, b.Writable)
		case s.MemSiz > b.Load:
			return fmt.Errorf("LOAD segment %d needs %d bytes of memory, over the budget %d", i, s.MemSiz, b.Load)
		}
	}
	if sum := SumMem(segs); sum > b.Sum {
		return fmt.Errorf("the LOAD segments need %d bytes of memory together, over the budget %d", sum, b.Sum)
	}
	return nil
}

func cmdMemSize(args []string, stdout io.Writer) error {
	fset := flag.NewFlagSet("memsize", flag.ContinueOnError)
	in, ipk := fset.String("in", "", ""), fset.String("ipk", "", "")
	b := MemBudget{Writable: routerMaxWritable, Load: routerMaxLoad, Sum: routerMaxSum}
	fset.Uint64Var(&b.Writable, "max-writable", b.Writable, "")
	fset.Uint64Var(&b.Load, "max-load", b.Load, "")
	fset.Uint64Var(&b.Sum, "max-sum", b.Sum, "")
	if err := parse(fset, args); err != nil || (*in == "") == (*ipk == "") || b.Writable == 0 || b.Load == 0 || b.Sum == 0 {
		return fmt.Errorf("%w: memsize needs -in ELF or -ipk PACKAGE, and budgets above 0 [-max-writable -max-load -max-sum]", errUsage)
	}
	prog, err := memProgram(*in, *ipk)
	if err != nil {
		return err
	}
	f, err := elf.NewFile(bytes.NewReader(prog))
	if err != nil {
		return err
	}
	segs := LoadSegments(f.Progs)
	for i, s := range segs {
		kind := "read-only"
		if s.Writable {
			kind = "writable"
		}
		fmt.Fprintf(stdout, "load\t%d\t%s\tfilesiz\t%d\tmemsiz\t%d\n", i, kind, s.FileSiz, s.MemSiz)
	}
	fmt.Fprintf(stdout, "load\tsum\tmemsiz\t%d\n", SumMem(segs))
	fmt.Fprintf(stdout, "budget\twritable\t%d\tload\t%d\tsum\t%d\n", b.Writable, b.Load, b.Sum)
	return b.Check(segs)
}

// memProgram reads the program: the file in, or usr/sbin/nmbd of the package ipk.
func memProgram(in, ipk string) ([]byte, error) {
	if in != "" {
		return readBounded(in)
	}
	pkg, err := readBounded(ipk)
	if err != nil {
		return nil, err
	}
	return ProgramOfIpk(pkg)
}

// readBounded reads a regular file of at most maxPackageBytes.
func readBounded(path string) ([]byte, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readCapped(f, filepath.Base(path))
}

// readCapped reads all of r, at most maxPackageBytes; more is an error, not a cut.
func readCapped(r io.Reader, what string) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxPackageBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	if len(b) > maxPackageBytes {
		return nil, fmt.Errorf("%s is longer than %d bytes", what, maxPackageBytes)
	}
	return b, nil
}

// ProgramOfIpk takes usr/sbin/nmbd out of a package as Build makes it (an outer tar.gz with
// data.tar.gz in it). Both archives must be, byte for byte, what this tool's writer writes
// for their members (strictEntry), and the program must be there exactly once.
func ProgramOfIpk(pkg []byte) ([]byte, error) {
	data, err := strictEntry(pkg, "/"+ipkDataName, false)
	if err != nil {
		return nil, fmt.Errorf("package: %w", err)
	}
	prog, err := strictEntry(data, binPath, true)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ipkDataName, err)
	}
	return prog, nil
}

// strictEntry is the content of the regular file want (an absolute clean path) in a tar.gz
// that tarGz wrote (with the parent folders when dirs is set).
//
// Why byte equality and not a list of header rules (recheck n1b of RT-1043b2a): two readers
// of one tar header can see two files. Go's reader ignores the prefix field of a header
// without the ustar magic; the opkg of the image joins it to the name, so a member Go calls
// "./nmbd" was installed over usr/sbin/nmbd. Every such difference lies in bytes one reader
// skips. So the members are read (leniently, by Go), written again by the writer itself
// (tarOf), and the result must be the very bytes that were read: then the archive is the
// writer's own form of these members, in which no field is filled that the writer leaves
// empty, and a reader that looks at other fields than Go does finds nothing in them. The
// rules before it (one gzip stream, member names, types, header format, modes, no path
// twice) give the refusal a reason; the comparison is the rule.
func strictEntry(archive []byte, want string, dirs bool) ([]byte, error) {
	raw, err := oneGzipStream(archive)
	if err != nil {
		return nil, err
	}
	files, mtime, err := readMembers(raw)
	if err != nil {
		return nil, err
	}
	canon, err := tarOf(files, mtime, dirs)
	if err != nil {
		return nil, err
	}
	if at := firstDifference(canon, raw); at >= 0 {
		return nil, fmt.Errorf("the archive is not what ipktool build writes for its %d files: the first other byte is at offset %d (header block or content of the member there; lengths %d and %d)",
			len(files), at, len(raw), len(canon))
	}
	var found []byte
	for _, f := range files {
		if strings.HasPrefix(want, f.Path+"/") {
			return nil, fmt.Errorf("%s on the way to %s is not a folder", f.Path, want)
		}
		if f.Path == want {
			found = f.Body
		}
	}
	if found == nil {
		return nil, fmt.Errorf("no %s", want)
	}
	return found, nil
}

// oneGzipStream is the content of an archive that is one gzip stream and nothing else: no
// second stream (in which a second archive could lie) and no byte behind it.
func oneGzipStream(archive []byte) ([]byte, error) {
	br := bytes.NewReader(archive)
	zr, err := gzip.NewReader(br)
	if err != nil {
		return nil, err
	}
	zr.Multistream(false)
	raw, err := readCapped(zr, "the archive")
	if err != nil {
		return nil, err
	}
	if br.Len() != 0 {
		return nil, fmt.Errorf("%d bytes follow the gzip stream (a second stream or other data)", br.Len())
	}
	return raw, nil
}

// readMembers reads the regular files of a tar stream as the writer's input: path, mode,
// content, and the one time of the archive (that of its first member; another time on a
// later member fails the comparison). Folders are not kept: the writer makes them from the
// files' paths. Anything the writer does not write is refused here by name: a member that is
// neither a regular file nor a folder, a header that is not in the GNU format the writer
// uses (v7 without magic, ustar, star, PAX), a name that is not the writer's spelling, a
// mode other than 0644 and 0755, a path twice.
func readMembers(raw []byte) ([]File, time.Time, error) {
	var files []File
	var mtime time.Time
	seen := map[string]bool{}
	tr := tar.NewReader(bytes.NewReader(raw))
	for n := 0; ; n++ {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, mtime, err
		}
		if n == 0 {
			mtime = h.ModTime
		}
		p, err := memberPath(h)
		if err != nil {
			return nil, mtime, err
		}
		if h.Typeflag == tar.TypeDir {
			continue
		}
		if seen[p] {
			return nil, mtime, fmt.Errorf("%s is there twice", p)
		}
		seen[p] = true
		body, err := readCapped(tr, p)
		if err != nil {
			return nil, mtime, err
		}
		files = append(files, File{Path: p, Mode: h.Mode, Body: body})
	}
	if len(files) == 0 {
		return nil, mtime, errors.New("no file in the archive")
	}
	return files, mtime, nil
}

// memberPath is the absolute, clean path of an archive member, or an error for a member the
// writer does not write: another type than regular file and folder (a link could lead
// elsewhere), another header format than GNU, a regular file with another mode than 0644
// and 0755, and any name that is not the one spelling tarOf writes: "./" and a clean relative
// path, for a folder with one "/" at its end. An absolute name, a ".." or "." segment, an
// empty segment ("//"), a name without "./", the root "./" itself: none is read past.
func memberPath(h *tar.Header) (string, error) {
	name := h.Name
	switch h.Typeflag {
	case tar.TypeDir:
		trimmed, ok := strings.CutSuffix(name, "/")
		if !ok {
			return "", fmt.Errorf("folder %q is not written with a slash at its end", h.Name)
		}
		name = trimmed
	case tar.TypeReg:
		if h.Mode != 0o644 && h.Mode != 0o755 {
			return "", fmt.Errorf("member %q has the mode %o, not 644 or 755", h.Name, h.Mode)
		}
	default:
		return "", fmt.Errorf("member %q (type %q) is not a regular file or a folder", h.Name, h.Typeflag)
	}
	if h.Format != tar.FormatGNU || len(h.PAXRecords) != 0 {
		return "", fmt.Errorf("the header of %q is not in the GNU format ipktool build writes (%v)", h.Name, h.Format)
	}
	rest, ok := strings.CutPrefix(name, "./")
	if !ok || rest == "" || rest == ".." || strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, "../") || path.Clean(rest) != rest {
		return "", fmt.Errorf("member name %q is not ./ and a clean relative path", h.Name)
	}
	return "/" + rest, nil
}

// firstDifference is the offset of the first byte in which a and b differ (the shorter one's
// length when one is the start of the other), or -1 when they are the same.
func firstDifference(a, b []byte) int {
	n := min(len(a), len(b))
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	if len(a) != len(b) {
		return n
	}
	return -1
}
