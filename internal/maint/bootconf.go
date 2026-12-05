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
// install_drive_config): a person may put a settings file on the SD card's FAT boot partition.
// The helper reads it as untrusted input (size cap, strict INI, only known keys, no secret) and
// retires it (renamed to .imported, or .refused when it does not parse) before anything is
// applied, so it is never taken twice; the store's package names, reads and renames the file
// (config.BootFiles: T-30 lets only it name the file), and hands the accepted lines to nmbd in BootImportName, which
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
	BootCodeSecret  = "secret"
	BootCodeUnknown = "unknown"
	BootCodeInvalid = "invalid"
)

// BootSys is the machine side of the import.
type BootSys interface {
	// ReadBootConf reads the card's file of a name in a folder (a regular file, no link) of at
	// most max bytes; os.ErrNotExist when there is none.
	ReadBootConf(dir, name string, max int) ([]byte, error)
	// Retire renames the card's file of a name in a folder next to itself: imported, else refused.
	Retire(dir, name string, imported bool) error
	// WriteImport writes BootImportName in nmbd's folder, owned as the folder.
	WriteImport(b []byte) error
}

// BootReport is the import's outcome for the status (names and codes, never a value).
type BootReport struct {
	Dir     string   `json:"dir"`            // the card's folder the file was in
	File    string   `json:"file,omitempty"` // its name: nmb.conf, or Python's nmb.ini
	Result  string   `json:"result"`         // imported, refused, failed
	Keys    []string `json:"keys"`
	Refused []string `json:"refused"`      // "section.key:code"
	At      int64    `json:"at,omitempty"` // Unix seconds of the import (package LEFTOVERS-1)
}

// BootImporter runs the import. Check gives the code of a refused key and value ("" accepted).
type BootImporter struct {
	Sys   BootSys
	Dirs  []string // the card's folders, in order
	Names []string // the file's names, in order (BootConfNames)
	Check func(name, value string) string
	// Done is this run's report (nil: no file was found), for the helper's journal line.
	Done *BootReport
}

// ErrBootConf is a file that does not parse; nothing of it is taken.
var ErrBootConf = errors.New("maint: the boot settings file does not parse")

// Run imports the first file found (each folder in order, each name in order in it); nil when
// there is none. One file a run: a second is taken at the next boot.
func (b *BootImporter) Run() *BootReport {
	for _, p := range b.Dirs {
		for _, n := range b.Names {
			raw, err := b.Sys.ReadBootConf(p, n, bootConfMax)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			b.Done = b.take(p, n, raw, err)
			return b.Done
		}
	}
	return nil
}

func (b *BootImporter) take(path, name string, raw []byte, readErr error) *BootReport {
	rep := &BootReport{Dir: path, File: name, Keys: []string{}, Refused: []string{}}
	lines, err := ParseBootConf(raw)
	if readErr != nil || err != nil {
		rep.Result = "refused"
		if b.Sys.Retire(path, name, false) != nil {
			rep.Result = "failed"
		}
		return rep
	}
	// renamed first: whatever happens next, the file is never taken again
	if b.Sys.Retire(path, name, true) != nil {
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
