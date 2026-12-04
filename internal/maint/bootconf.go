//go:build !router

package maint

import (
	"bytes"
	"errors"
	"os"
	"slices"
	"strings"
	"unicode/utf8"
)

// The boot partition's settings file (package MISCGAPS b; Python's find_drive_config_path and
// install_drive_config): a person may put nmb.conf on the SD card's FAT boot partition. The
// helper reads it as untrusted input (size cap, strict INI, only known keys, no secret), renames
// it to nmb.conf.imported (nmb.conf.refused when it does not parse) before anything is applied,
// so it is never taken twice, and hands the accepted lines to nmbd in BootImportName, which
// nmbd applies through its settings checks and removes. Python took a secret from the card as
// it was (its own copy masked them with __KEEP_CURRENT__); here a secret key is refused and
// named in the report, because the card stays readable by anyone holding it.

// Limits and names of the boot file.
const (
	bootConfMax     = 16 << 10
	bootValueMax    = 1024
	bootKeysMax     = 200
	bootNameMax     = 64
	BootImportName  = "bootconf-import.conf" // in nmbd's folder, owned as the folder, 0600
	suffixImported  = ".imported"
	suffixRefused   = ".refused"
	BootCodeSecret  = "secret"
	BootCodeUnknown = "unknown"
	BootCodeInvalid = "invalid"
)

// BootConfPaths are the files looked for, in order: Raspberry Pi OS and Ubuntu mount the FAT
// partition at /boot/firmware, others at /boot.
func BootConfPaths() []string { return []string{"/boot/firmware/nmb.conf", "/boot/nmb.conf"} }

// BootSys is the machine side of the import.
type BootSys interface {
	// ReadBootConf reads a regular file (no link) of at most max bytes; os.ErrNotExist when none.
	ReadBootConf(path string, max int) ([]byte, error)
	Rename(from, to string) error
	// WriteImport writes BootImportName in nmbd's folder, owned as the folder.
	WriteImport(b []byte) error
}

// BootReport is the import's outcome for the status (names and codes, never a value).
type BootReport struct {
	Path    string   `json:"path"`
	Result  string   `json:"result"` // imported, refused, failed
	Keys    []string `json:"keys"`
	Refused []string `json:"refused"` // "section.key:code"
}

// BootImporter runs the import. Check gives the code of a refused key and value ("" accepted).
type BootImporter struct {
	Sys   BootSys
	Paths []string
	Check func(name, value string) string
	// Done is this run's report (nil: no file was found), for the helper's journal line.
	Done *BootReport
}

// ErrBootConf is a file that does not parse; nothing of it is taken.
var ErrBootConf = errors.New("maint: the boot settings file does not parse")

// Run imports the first file found; nil when there is none.
func (b *BootImporter) Run() *BootReport {
	for _, p := range b.Paths {
		raw, err := b.Sys.ReadBootConf(p, bootConfMax)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		b.Done = b.take(p, raw, err)
		return b.Done
	}
	return nil
}

func (b *BootImporter) take(path string, raw []byte, readErr error) *BootReport {
	rep := &BootReport{Path: path, Keys: []string{}, Refused: []string{}}
	lines, err := ParseBootConf(raw)
	if readErr != nil || err != nil {
		rep.Result = "refused"
		if b.Sys.Rename(path, path+suffixRefused) != nil {
			rep.Result = "failed"
		}
		return rep
	}
	// renamed first: whatever happens next, the file is never taken again
	if b.Sys.Rename(path, path+suffixImported) != nil {
		rep.Result = "failed"
		return rep
	}
	var out bytes.Buffer
	for _, l := range lines {
		if code := b.Check(l.Name, l.Value); code != "" {
			rep.Refused = append(rep.Refused, l.Name+":"+code)
			continue
		}
		rep.Keys = append(rep.Keys, l.Name)
		out.WriteString(l.Name + " = " + l.Value + "\n")
	}
	rep.Result = "imported"
	if out.Len() > 0 && b.Sys.WriteImport(out.Bytes()) != nil {
		rep.Result = "failed"
	}
	return rep
}

// BootLine is one key line: "section.key" and its value.
type BootLine struct{ Name, Value string }

// ParseBootConf is the strict INI reader of the boot file: UTF-8 without NUL, LF or CRLF
// lines, "#" and ";" comments, [section] heads and "key = value" lines of lower-case names
// under a head, each key once, values without control characters.
func ParseBootConf(b []byte) ([]BootLine, error) {
	if len(b) > bootConfMax || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return nil, ErrBootConf
	}
	var out []BootLine
	section := ""
	for _, raw := range strings.Split(string(b), "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		switch {
		case line == "" || line[0] == '#' || line[0] == ';':
			continue
		case line[0] == '[':
			name, ok := strings.CutSuffix(line[1:], "]")
			if !ok || !bootName(name) {
				return nil, ErrBootConf
			}
			section = name
			continue
		}
		l, ok := bootKV(section, line)
		if !ok || len(out) == bootKeysMax || slices.ContainsFunc(out, func(o BootLine) bool { return o.Name == l.Name }) {
			return nil, ErrBootConf
		}
		out = append(out, l)
	}
	return out, nil
}

func bootKV(section, line string) (BootLine, bool) {
	k, v, ok := strings.Cut(line, "=")
	k, v = strings.TrimSpace(k), strings.TrimSpace(v)
	if !ok || section == "" || !bootName(k) || len(v) > bootValueMax ||
		strings.ContainsFunc(v, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return BootLine{}, false
	}
	return BootLine{Name: section + "." + k, Value: v}, true
}

// bootName: 1-64 bytes of a-z, 0-9 and "_".
func bootName(s string) bool {
	if s == "" || len(s) > bootNameMax {
		return false
	}
	for i := range len(s) {
		if c := s[i]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}
