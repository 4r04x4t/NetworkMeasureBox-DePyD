// Command ipktool builds the nmbd .ipk for OpenWrt without the OpenWrt SDK and signs and checks
// files in the usign format (package RT-1043a). It never makes a key: the real NMB key stays on
// the owner's PC, and the tests make throw-away keys in their own temporary folder.
//
//	ipktool build  -bin FILE -files DIR -control DIR -version V -arch A -mtime UNIX -out DIR
//	ipktool sign   -key SECRETKEY -in FILE -out SIGFILE
//	ipktool verify -pub PUBLICKEY -in FILE -sig SIGFILE
//	ipktool version -time UNIX -hash HEX
//	ipktool check  -manifest MANIFEST -ipk FILE
//	ipktool pubkey -in SSHPUBKEY -out STAGED -body BODYFILE
//	ipktool imagesize -in IMAGE [-overlay-min BYTES]
//	ipktool memsize -in ELF | -ipk PACKAGE [-max-writable BYTES] [-max-load BYTES] [-max-sum BYTES]
//	ipktool agent  -sock PATH -key AUTHORIZED_KEYS   (test aid: an ssh agent without a private key)
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

const (
	exitOK     = 0
	exitFail   = 1
	exitUsage  = 2
	binPath    = "/usr/sbin/nmbd"
	pkgName    = "nmbd"
	pkgDepends = "libc, procd-ujail" // no procd-seccomp: nmbd installs its own filter (RT-1043a3 B2)
	pkgDesc    = "NetworkMeasureBox measuring probe (Go test vehicle, RT-1043a)"
	// No Require-User (package DIAG-1): the postinst adds user and group nmb itself; the stock
	// handling of Require-User raced with /etc/uci-defaults/13_fix-group-user (control/postinst).
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: ipktool build|sign|verify|version|check|pubkey|imagesize|memsize|agent [flags]")
		return exitUsage
	}
	cmds := map[string]func([]string, io.Writer) error{"build": cmdBuild, "sign": cmdSign, "verify": cmdVerify, "version": cmdVersion,
		"check": cmdCheck, "pubkey": cmdPubkey, "imagesize": cmdImageSize, "memsize": cmdMemSize, "agent": cmdAgent}
	cmd, ok := cmds[args[0]]
	if !ok {
		fmt.Fprintf(stderr, "ipktool: unknown command %q\n", args[0])
		return exitUsage
	}
	if err := cmd(args[1:], stdout); err != nil {
		fmt.Fprintf(stderr, "ipktool %s: %v\n", args[0], err)
		if errors.Is(err, errUsage) {
			return exitUsage
		}
		return exitFail
	}
	return exitOK
}

var errUsage = errors.New("usage")

func parse(fset *flag.FlagSet, args []string, required ...*string) error {
	fset.SetOutput(io.Discard)
	if err := fset.Parse(args); err != nil || fset.NArg() != 0 {
		return fmt.Errorf("%w: bad flags", errUsage)
	}
	for _, r := range required {
		if *r == "" {
			return fmt.Errorf("%w: a required flag is missing", errUsage)
		}
	}
	return nil
}

func cmdBuild(args []string, stdout io.Writer) error {
	fset := flag.NewFlagSet("build", flag.ContinueOnError)
	bin, files, control := fset.String("bin", "", ""), fset.String("files", "", ""), fset.String("control", "", "")
	version, arch, out := fset.String("version", "", ""), fset.String("arch", "", ""), fset.String("out", "", "")
	mtime := fset.Int64("mtime", -1, "")
	if err := parse(fset, args, bin, files, control, version, arch, out); err != nil || *mtime < 0 {
		return fmt.Errorf("%w: build needs -bin -files -control -version -arch -mtime -out", errUsage)
	}
	data, err := readTree(*files, "/")
	if err != nil {
		return err
	}
	body, err := readRegular(*bin)
	if err != nil {
		return err
	}
	data = append(data, File{Path: binPath, Mode: 0o755, Body: body})
	ctl, err := readTree(*control, "")
	if err != nil {
		return err
	}
	m := Meta{Name: pkgName, Version: *version, Arch: *arch, Depends: pkgDepends, Description: pkgDesc}
	p, err := Build(m, data, ctl, time.Unix(*mtime, 0).UTC())
	if err != nil {
		return err
	}
	return writeOutputs(*out, p, stdout)
}

func writeOutputs(dir string, p Package, stdout io.Writer) error {
	outs := map[string][]byte{
		p.FileName():               p.Bytes,
		p.FileName() + ".manifest": []byte(p.Manifest()),
		"Packages":                 []byte(p.IndexEntry()),
	}
	for name, b := range outs {
		if err := os.WriteFile(filepath.Join(filepath.Clean(dir), name), b, 0o600); err != nil { // #nosec G703 -- the tool's own -out argument; names are fixed or validated metadata
			return err
		}
	}
	_, err := fmt.Fprintf(stdout, "%s\t%d\t%s\n", p.FileName(), len(p.Bytes), p.SHA256())
	return err
}

// readRegular reads a file that must be a regular file itself: a symbolic link in its place
// is refused, not followed (RT-1043b1, second check finding 6: nothing reaches the package
// through a link).
func readRegular(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: only a regular file is packed, not a link or another type", filepath.Base(path))
	}
	return os.ReadFile(path) // #nosec G304 -- the tool's own -bin argument, checked to be a regular file
}

// readTree reads the regular files below root through an os.Root, so a link cannot lead out of
// it; prefix "/" gives package paths, "" bare names. An executable source file gets mode 0755,
// any other 0644. Links and other types are refused, wherever they point: below the root (the
// walk does not follow them, and names each as an error) and the root itself.
func readTree(root, prefix string) ([]File, error) {
	if info, err := os.Lstat(root); err != nil {
		return nil, err
	} else if !info.IsDir() {
		return nil, fmt.Errorf("%s: the input folder must be a folder, not a link or another type", filepath.Base(root))
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	rfs := r.FS()
	var out []File
	err = fs.WalkDir(rfs, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s: only regular files are packed", p)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		body, err := fs.ReadFile(rfs, p)
		if err != nil {
			return err
		}
		mode := int64(0o644)
		if info.Mode().Perm()&0o100 != 0 {
			mode = 0o755
		}
		out = append(out, File{Path: prefix + p, Mode: mode, Body: body})
		return nil
	})
	return out, err
}

func cmdSign(args []string, stdout io.Writer) error {
	fset := flag.NewFlagSet("sign", flag.ContinueOnError)
	key, in, out := fset.String("key", "", ""), fset.String("in", "", ""), fset.String("out", "", "")
	if err := parse(fset, args, key, in, out); err != nil {
		return err
	}
	kb, err := os.ReadFile(*key)
	if err != nil {
		return err
	}
	k, err := ParseSecretKey(kb)
	if err != nil {
		return err
	}
	msg, err := os.ReadFile(*in)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Clean(*out), k.Sign(msg), 0o600) // #nosec G703 -- the tool's own -out argument
}

func cmdVerify(args []string, stdout io.Writer) error {
	fset := flag.NewFlagSet("verify", flag.ContinueOnError)
	pub, in, sig := fset.String("pub", "", ""), fset.String("in", "", ""), fset.String("sig", "", "")
	if err := parse(fset, args, pub, in, sig); err != nil {
		return err
	}
	pb, err := os.ReadFile(*pub)
	if err != nil {
		return err
	}
	p, err := ParsePublicKey(pb)
	if err != nil {
		return err
	}
	msg, err := os.ReadFile(*in)
	if err != nil {
		return err
	}
	sb, err := os.ReadFile(*sig)
	if err != nil {
		return err
	}
	if err := p.Verify(msg, sb); err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, "OK")
	return err
}
