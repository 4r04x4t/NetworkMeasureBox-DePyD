package main

// ipktool check -manifest M -ipk F (brief RT-1043a3 6.2 point 3, A3-R18): the signed manifest's
// file name, size and SHA-256 must equal the .ipk handed to the ImageBuilder.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const maxManifest = 4096

var (
	manifestFileRE = regexp.MustCompile(`^[A-Za-z0-9._~+-]{1,200}$`)
	sha256RE       = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Manifest is the parsed text of Package.Manifest.
type Manifest struct {
	File   string
	Size   int64
	SHA256 string
}

// ParseManifest accepts exactly the four lines Package.Manifest writes, in that order.
func ParseManifest(data []byte) (Manifest, error) {
	if len(data) > maxManifest {
		return Manifest{}, errors.New("manifest too long")
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) != 5 || lines[4] != "" || lines[0] != "nmb-ipk-manifest 1" {
		return Manifest{}, errors.New("not an nmb-ipk-manifest 1 of four lines")
	}
	var m Manifest
	var ok bool
	if m.File, ok = strings.CutPrefix(lines[1], "file "); !ok || !manifestFileRE.MatchString(m.File) {
		return Manifest{}, errors.New("manifest: bad file line")
	}
	size, ok := strings.CutPrefix(lines[2], "size ")
	n, err := strconv.ParseInt(size, 10, 64)
	if !ok || err != nil || n < 0 || strconv.FormatInt(n, 10) != size {
		return Manifest{}, errors.New("manifest: bad size line")
	}
	m.Size = n
	if m.SHA256, ok = strings.CutPrefix(lines[3], "sha256 "); !ok || !sha256RE.MatchString(m.SHA256) {
		return Manifest{}, errors.New("manifest: bad sha256 line")
	}
	return m, nil
}

// Matches compares the manifest with the file name, size and SHA-256 of an .ipk.
func (m Manifest) Matches(name string, body []byte) error {
	sum := sha256.Sum256(body)
	switch {
	case m.File != name:
		return fmt.Errorf("manifest names %s, the package is %s", m.File, name)
	case m.Size != int64(len(body)):
		return fmt.Errorf("manifest size %d, the package has %d bytes", m.Size, len(body))
	case m.SHA256 != hex.EncodeToString(sum[:]):
		return errors.New("manifest SHA-256 differs from the package")
	}
	return nil
}

func cmdCheck(args []string, stdout io.Writer) error {
	fset := flag.NewFlagSet("check", flag.ContinueOnError)
	man, ipk := fset.String("manifest", "", ""), fset.String("ipk", "", "")
	if err := parse(fset, args, man, ipk); err != nil {
		return err
	}
	mb, err := readLimited(*man, maxManifest+1)
	if err != nil {
		return err
	}
	m, err := ParseManifest(mb)
	if err != nil {
		return err
	}
	body, err := os.ReadFile(filepath.Clean(*ipk))
	if err != nil {
		return err
	}
	if err := m.Matches(filepath.Base(*ipk), body); err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, "OK")
	return err
}
