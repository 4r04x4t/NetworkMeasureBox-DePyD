package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// The allow-list spec/files/openers.json (F-04a 6.3 T-30; brief C-01 9, O-F04-198, O-F04-199).
const (
	allowSchema   = "meta/file-openers.schema.json"
	allowFormat   = 1
	pendingPrefix = "pending:"
	writerOwner   = "C-01"
	maxAllowBytes = 64 << 10
	modeRead      = "read"
	modeWrite     = "write"
	// neverOwner never opens nmb.conf: its root actions hand their text to the store (O-F04-645).
	neverOwner = "P-03"
)

// Opener is one row of the allow-list: one package and one entry it opens (O-F04-199).
type Opener struct {
	Package      string `json:"package"`
	Entry        string `json:"entry"`
	Mode         string `json:"mode"`
	ReadingRules bool   `json:"reading_rules"`
	Reason       string `json:"reason"`
	Owner        string `json:"owner"`
}

// AllowList is spec/files/openers.json. Entries are every path table entry that names the file
// (the native ones and the Python entries of the migrating box, F-04d 4.9.6); Names are the file
// names and the temporary prefix; Openers are the rows.
type AllowList struct {
	Schema  string   `json:"$schema"`
	Format  int      `json:"format"`
	Desc    string   `json:"desc"`
	Entries []string `json:"entries"`
	Names   []string `json:"names"`
	Openers []Opener `json:"openers"`
}

func ownerRe() *regexp.Regexp   { return regexp.MustCompile(`^[A-Z][A-Z0-9]?-[0-9]{2}[a-z]?$`) }
func packageRe() *regexp.Regexp { return regexp.MustCompile(`^nmb(/[a-z0-9][a-z0-9_.-]*)+$`) }

// ParseAllowList reads the allow-list strictly: no unknown member, nothing after the value, and
// every rule of O-F04-199: the write rows are C-01's store, every other row is read-only, each
// row names one of the entries and uses the reading rules, a reason each, P-03 never.
func ParseAllowList(data []byte) (*AllowList, error) {
	if len(data) > maxAllowBytes {
		return nil, fmt.Errorf("openers.json: more than %d bytes", maxAllowBytes)
	}
	var a AllowList
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		return nil, fmt.Errorf("openers.json: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("openers.json: data after the JSON value")
	}
	if err := a.check(); err != nil {
		return nil, fmt.Errorf("openers.json: %w", err)
	}
	return &a, nil
}

func (a *AllowList) check() error {
	if a.Schema != allowSchema || a.Format != allowFormat {
		return fmt.Errorf("$schema %q format %d", a.Schema, a.Format)
	}
	if len(a.Entries) == 0 || len(a.Names) == 0 {
		return errors.New("no entries or names")
	}
	for _, n := range append(append([]string{}, a.Entries...), a.Names...) {
		if strings.TrimSpace(n) != n || n == "" || strings.ContainsAny(n, " \t") {
			return fmt.Errorf("name %q", n)
		}
	}
	store := ""
	for i, o := range a.Openers {
		if err := o.check(a.Entries); err != nil {
			return fmt.Errorf("openers[%d]: %w", i, err)
		}
		if o.Mode != modeWrite {
			continue
		}
		if store != "" && o.Package != store {
			return fmt.Errorf("openers[%d]: a second package writes the file (only the store does)", i)
		}
		store = o.Package
	}
	if store == "" {
		return errors.New("no write row: the store writes the file")
	}
	return nil
}

func (o Opener) check(entries []string) error {
	pending, isPending := strings.CutPrefix(o.Package, pendingPrefix)
	switch {
	case !ownerRe().MatchString(o.Owner):
		return fmt.Errorf("owner %q", o.Owner)
	case o.Owner == neverOwner:
		return fmt.Errorf("%s never opens nmb.conf (O-F04-645)", neverOwner)
	case isPending && pending != o.Owner:
		return fmt.Errorf("package %q holds the place of another owner than %s", o.Package, o.Owner)
	case !isPending && !packageRe().MatchString(o.Package):
		return fmt.Errorf("package %q", o.Package)
	case !slices.Contains(entries, o.Entry):
		return fmt.Errorf("entry %q is not one of the entries", o.Entry)
	case o.Mode != modeRead && o.Mode != modeWrite:
		return fmt.Errorf("mode %q", o.Mode)
	case o.Mode == modeWrite && o.Owner != writerOwner:
		return fmt.Errorf("only %s writes nmb.conf", writerOwner)
	case !o.ReadingRules:
		return errors.New("every opener uses the reading rules of F-04c 3.9.1")
	case strings.TrimSpace(o.Reason) == "":
		return errors.New("no reason")
	}
	return nil
}

// rows returns the rows of a Go package; a pending row belongs to no package.
func (a *AllowList) rows(pkg string) []Opener {
	var out []Opener
	for _, o := range a.Openers {
		if o.Package == pkg && !strings.HasPrefix(pkg, pendingPrefix) {
			out = append(out, o)
		}
	}
	return out
}

// Allowed reports whether a Go package has a row of the allow-list.
func (a *AllowList) Allowed(pkg string) bool { return len(a.rows(pkg)) > 0 }

// mayName reports whether a package may name the target: a file name or the temporary prefix
// when it has a row, an entry only when one of its rows names that entry.
func (a *AllowList) mayName(pkg string, t target) bool {
	for _, o := range a.rows(pkg) {
		if !t.entry || o.Entry == t.name {
			return true
		}
	}
	return false
}

// readOnly reports whether a package's rows are all read-only (it may name, never write).
func (a *AllowList) readOnly(pkg string) bool {
	rows := a.rows(pkg)
	return len(rows) > 0 && !slices.ContainsFunc(rows, func(o Opener) bool { return o.Mode == modeWrite })
}
