package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Allowed values of the package metadata (opkg control fields). Anything else is refused.
var (
	nameRE    = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]{0,31}$`)
	versionRE = regexp.MustCompile(`^[0-9][A-Za-z0-9.+~-]{0,63}$`)
	archRE    = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
	userRE    = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,15}=[0-9]{1,5}:[a-z][a-z0-9_-]{0,15}=[0-9]{1,5}$`)
)

const (
	// Control fields without personal data (brief RT-1043a3 8.4): the project, not a person.
	pkgMaintainer = "NetworkMeasureBox contributors"
	pkgLicense    = "MIT"
	debianBinary  = "2.0\n"
	maxFileBytes  = 16 << 20 // no file of this package is near this; a larger one is a mistake
	maxDescLength = 200
)

// Meta is the control part of one package.
type Meta struct {
	Name, Version, Arch, Depends, RequireUser, Description string
}

// File is one file of the data or control archive.
type File struct {
	Path string // absolute in the package for data files, a bare name for control files
	Mode int64
	Body []byte
}

// Package is the built .ipk and the facts the feed index and the manifest need.
type Package struct {
	Meta          Meta
	Bytes         []byte
	InstalledSize int64
}

func (m Meta) validate() error {
	checks := []struct {
		field, value string
		re           *regexp.Regexp
	}{{"name", m.Name, nameRE}, {"version", m.Version, versionRE}, {"arch", m.Arch, archRE}}
	for _, c := range checks {
		if !c.re.MatchString(c.value) {
			return fmt.Errorf("package %s %q is not allowed", c.field, c.value)
		}
	}
	if m.RequireUser != "" && !userRE.MatchString(m.RequireUser) {
		return fmt.Errorf("Require-User %q is not allowed", m.RequireUser)
	}
	if m.Description == "" || len(m.Description) > maxDescLength || strings.ContainsAny(m.Description, "\r\n") {
		return errors.New("description must be one line of 1 to 200 bytes")
	}
	if strings.ContainsAny(m.Depends, "\r\n") {
		return errors.New("depends must be one line")
	}
	return nil
}

// controlText is the opkg control file.
func (m Meta) controlText(installed int64) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Package: %s\nVersion: %s\n", m.Name, m.Version)
	if m.Depends != "" {
		fmt.Fprintf(&b, "Depends: %s\n", m.Depends)
	}
	if m.RequireUser != "" {
		fmt.Fprintf(&b, "Require-User: %s\n", m.RequireUser)
	}
	fmt.Fprintf(&b, "Maintainer: %s\nLicense: %s\n", pkgMaintainer, pkgLicense)
	fmt.Fprintf(&b, "Source: NetworkMeasureBox\nSection: net\nArchitecture: %s\nInstalled-Size: %d\nDescription: %s\n",
		m.Arch, installed, m.Description)
	return b.String()
}

// checkDataPath refuses paths that are relative, not clean or leave the root.
func checkDataPath(p string) error {
	if !strings.HasPrefix(p, "/") || path.Clean(p) != p || p == "/" {
		return fmt.Errorf("data path %q must be absolute and clean", p)
	}
	return nil
}

func checkControlName(n string) error {
	switch n {
	case "postinst", "prerm", "postrm", "preinst", "conffiles":
		return nil
	}
	return fmt.Errorf("control file %q is not allowed", n)
}

// Build makes the .ipk: an outer tar.gz with debian-binary, control.tar.gz and data.tar.gz, the
// layout ipkg-build of OpenWrt 22.03 writes. Owner and group are 0, times are mtime: the same
// input gives the same bytes.
func Build(m Meta, data, control []File, mtime time.Time) (Package, error) {
	if err := m.validate(); err != nil {
		return Package{}, err
	}
	var installed int64
	seen := make(map[string]bool, len(data))
	for _, f := range data {
		if err := checkDataPath(f.Path); err != nil {
			return Package{}, err
		}
		if seen[f.Path] {
			return Package{}, fmt.Errorf("data path %q given twice", f.Path)
		}
		seen[f.Path] = true
		installed += int64(len(f.Body))
	}
	ctl := []File{{Path: "control", Mode: 0o644, Body: []byte(m.controlText(installed))}}
	for _, f := range control {
		if err := checkControlName(f.Path); err != nil {
			return Package{}, err
		}
		ctl = append(ctl, f)
	}
	dataTGZ, err := tarGz(data, mtime, true)
	if err != nil {
		return Package{}, fmt.Errorf("data archive: %w", err)
	}
	ctlTGZ, err := tarGz(ctl, mtime, false)
	if err != nil {
		return Package{}, fmt.Errorf("control archive: %w", err)
	}
	outer, err := tarGz([]File{
		{Path: "debian-binary", Mode: 0o644, Body: []byte(debianBinary)},
		{Path: "data.tar.gz", Mode: 0o644, Body: dataTGZ},
		{Path: "control.tar.gz", Mode: 0o644, Body: ctlTGZ},
	}, mtime, false)
	if err != nil {
		return Package{}, fmt.Errorf("outer archive: %w", err)
	}
	return Package{Meta: m, Bytes: outer, InstalledSize: installed}, nil
}

// tarGz is tarOf, compressed.
func tarGz(files []File, mtime time.Time, dirs bool) ([]byte, error) {
	raw, err := tarOf(files, mtime, dirs)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(raw); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// tarOf writes files as "./name" entries, with the parent folders when dirs is set: the one
// form of an archive this tool writes, and therefore the one form its reader accepts
// (memsize.go, strictEntry, which writes what it read with this function and compares).
func tarOf(files []File, mtime time.Time, dirs bool) ([]byte, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if dirs {
		for _, d := range parentDirs(files) {
			if err := writeEntry(tw, &tar.Header{Typeflag: tar.TypeDir, Name: "." + d + "/", Mode: 0o755}, nil, mtime); err != nil {
				return nil, err
			}
		}
	}
	for _, f := range files {
		if len(f.Body) > maxFileBytes {
			return nil, fmt.Errorf("%s: %d bytes is over the limit", f.Path, len(f.Body))
		}
		name := "./" + strings.TrimPrefix(f.Path, "/")
		h := &tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: f.Mode, Size: int64(len(f.Body))}
		if err := writeEntry(tw, h, f.Body, mtime); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeEntry(tw *tar.Writer, h *tar.Header, body []byte, mtime time.Time) error {
	h.ModTime, h.Uid, h.Gid, h.Uname, h.Gname, h.Format = mtime, 0, 0, "root", "root", tar.FormatGNU
	if err := tw.WriteHeader(h); err != nil {
		return fmt.Errorf("%s: %w", h.Name, err)
	}
	if _, err := tw.Write(body); err != nil {
		return fmt.Errorf("%s: %w", h.Name, err)
	}
	return nil
}

func parentDirs(files []File) []string {
	seen := map[string]bool{}
	for _, f := range files {
		for d := path.Dir(f.Path); d != "/" && d != "."; d = path.Dir(d) {
			seen[d] = true
		}
	}
	out := make([]string, 0, len(seen))
	for d := range seen {
		out = append(out, d)
	}
	sort.Strings(out) // a parent sorts before its children
	return out
}

func (p Package) FileName() string {
	return p.Meta.Name + "_" + p.Meta.Version + "_" + p.Meta.Arch + ".ipk"
}

func (p Package) SHA256() string {
	s := sha256.Sum256(p.Bytes)
	return hex.EncodeToString(s[:])
}

// IndexEntry is the package's stanza of the feed's Packages file.
func (p Package) IndexEntry() string {
	m := p.Meta
	var b strings.Builder
	fmt.Fprintf(&b, "Package: %s\nVersion: %s\n", m.Name, m.Version)
	if m.Depends != "" {
		fmt.Fprintf(&b, "Depends: %s\n", m.Depends)
	}
	if m.RequireUser != "" {
		fmt.Fprintf(&b, "Require-User: %s\n", m.RequireUser)
	}
	fmt.Fprintf(&b, "Section: net\nArchitecture: %s\nInstalled-Size: %d\nFilename: %s\nSize: %d\nSHA256sum: %s\nDescription: %s\n\n",
		m.Arch, p.InstalledSize, p.FileName(), len(p.Bytes), p.SHA256(), m.Description)
	return b.String()
}

// Manifest is the text the NMB signature covers (on top of the usign signature of the feed
// index): format line, file name, size and SHA-256 of the .ipk. It is verified with
// `usign -V -m <manifest> -x <manifest>.sig -p <NMB public key>` on the router.
func (p Package) Manifest() string {
	return fmt.Sprintf("nmb-ipk-manifest 1\nfile %s\nsize %d\nsha256 %s\n", p.FileName(), len(p.Bytes), p.SHA256())
}
