//go:build !router

package termcolor

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"nmb/internal/addons"
)

// Environment names (brief P-09 6.1).
const (
	EnvNoColor = "NO_COLOR"
	EnvTerm    = "TERM"
	EnvDepth   = "COLORTERM"
	EnvBG      = "NMB_COLOR_BG"
	EnvScheme  = "NMB_CLI_COLORS"
	// NoteUnused is the one note for every scheme that cannot be used (missing, unreadable,
	// refused): it tells none of them apart and carries no byte of the file.
	NoteUnused = "colour scheme not used\n"
)

// Depths of a terminal.
const (
	Depth16  = 16
	Depth256 = 256
	Depth24  = 24
)

// Env is what the decision asks of the process; System is the real one.
type Env struct {
	Getenv func(string) string
	// Terminal reports the stream is a terminal.
	Terminal func(io.Writer) bool
	// ReadScheme reads a shipped scheme file (root-owned, regular, bounded).
	ReadScheme func(path string) ([]byte, error)
	// Root is the shipped add-on folder (<lib>/addons).
	Root string
}

// System is the process's environment and the machine's shipped folder.
func System() Env {
	exists := func(p string) bool { _, err := os.Lstat(p); return err == nil }
	return Env{Getenv: os.Getenv, Terminal: IsTerminal, ReadScheme: readScheme, Root: addons.ShippedRoot(exists)}
}

// Painter colours text for one stream; the zero value is plain.
type Painter struct {
	depth int
	roles map[string]Style
}

// Plain reports no colour.
func (p Painter) Plain() bool { return p.roles == nil }

// Decide is the painter for out (brief P-09 6.2): plain unless NO_COLOR is unset or empty, out
// is a terminal, TERM is set and not dumb, and NMB_CLI_COLORS names a shipped scheme that
// passes ParseScheme and has the terminal's variant (or "any"). A named scheme that cannot be
// used writes NoteUnused to errOut once.
func Decide(e Env, out, errOut io.Writer) Painter {
	id := e.Getenv(EnvScheme)
	term := e.Getenv(EnvTerm)
	if e.Getenv(EnvNoColor) != "" || id == "" || term == "" || term == "dumb" || !e.Terminal(out) {
		return Painter{}
	}
	p, ok := load(e, id)
	if !ok {
		_, _ = io.WriteString(errOut, NoteUnused)
		return Painter{}
	}
	return p
}

func load(e Env, id string) (Painter, bool) {
	if !ValidID(id) || e.Root == "" {
		return Painter{}, false
	}
	b, err := e.ReadScheme(filepath.Join(e.Root, addons.CLIFolder, id+".json"))
	if err != nil {
		return Painter{}, false
	}
	s, err := ParseScheme(b)
	if err != nil || s.ID != id {
		return Painter{}, false
	}
	roles, ok := s.Variants[variant(e.Getenv(EnvBG))]
	if !ok {
		roles, ok = s.Variants["any"]
	}
	if !ok {
		return Painter{}, false
	}
	return Painter{depth: depth(e.Getenv(EnvDepth), e.Getenv(EnvTerm)), roles: roles}, true
}

func variant(bg string) string {
	if bg == "dark" || bg == "light" {
		return bg
	}
	return "any"
}

func depth(colorterm, term string) int {
	switch {
	case colorterm == "truecolor" || colorterm == "24bit":
		return Depth24
	case strings.Contains(term, "256color"):
		return Depth256
	}
	return Depth16
}

// The terminals' device majors (Documentation/admin-guide/devices.txt): 4 virtual consoles and
// serial lines, 5 /dev/tty and /dev/console, 136-143 Unix98 pseudo-terminals. The test is fstat
// on the descriptor (allowed under the general filter, which refuses an ioctl like TCGETS).
const (
	majorTTY     = 4
	majorTTYAux  = 5
	majorPTSLow  = 136
	majorPTSHigh = 143
)

// IsTerminal reports a stream on a terminal device; anything without a descriptor is not.
func IsTerminal(w io.Writer) bool {
	f, ok := w.(interface{ Fd() uintptr })
	if !ok {
		return false
	}
	var st syscall.Stat_t
	if syscall.Fstat(int(f.Fd()), &st) != nil || st.Mode&syscall.S_IFMT != syscall.S_IFCHR { // #nosec G115 -- a descriptor fits an int
		return false
	}
	return terminalMajor(uint64(st.Rdev)) // #nosec G115 -- widening
}

// terminalMajor is the Linux major of a device number (glibc gnu_dev_major).
func terminalMajor(rdev uint64) bool {
	major := (rdev>>8)&0xfff | (rdev>>32)&^uint64(0xfff)
	return major == majorTTY || major == majorTTYAux || (major >= majorPTSLow && major <= majorPTSHigh)
}

// readScheme reads a shipped scheme: addons.ReadRootRegular, at most MaxSchemeBytes.
func readScheme(path string) ([]byte, error) { return addons.ReadRootRegular(path, MaxSchemeBytes) }
