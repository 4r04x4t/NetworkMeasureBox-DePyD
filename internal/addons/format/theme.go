// Package format is the add-on file format of package P-09s (brief P-09 4, addendum P-09s): the
// reader of the closed JSON subset and its phases A to E, the rules on integers (CheckValues),
// the canonical writer, the checker's verdict (writer and the parent's reader) and the
// signature check. Pure functions: no I/O, no floating point, no clock.
//
// Format nmb-theme/1 carries the colour tokens of web/general/styles/app.css :root and nothing
// else: no selector, url(), font, length, script or free text but the checked id, name and
// version. The token set is the one of app.css today (15 colours; the 8-token list of brief P-09
// 4.4 was written against int/2's older app.css): --nmb-shade (an rgba overlay) stays built in.
package format

// Kind is an add-on kind of the closed registry (P-09s 4). Only the theme kind is built.
type Kind string

// KindTheme is the Web UI theme.
const KindTheme Kind = "theme"

// Kinds is the closed list of add-on kinds; an add-on can never declare a new one.
func Kinds() []Kind { return []Kind{KindTheme} }

// KnownKind: k is a kind of the closed list.
func KnownKind(k string) bool {
	for _, x := range Kinds() {
		if string(x) == k {
			return true
		}
	}
	return false
}

// Format words and limits.
const (
	ThemeFormat = "nmb-theme/1"
	// PackageFormat is a theme package (P-09t): the manifest, CSSSeparator, a style sheet.
	PackageFormat = "nmb-theme/2"
	// CSSSeparator ends the manifest of a theme package; the style sheet follows it.
	CSSSeparator = "\n@nmb-css\n"
	// PackageLimit is the byte limit of a theme package.
	PackageLimit = ThemeLimit + sepLen + CSSLimit
	sepLen       = 10 // len(CSSSeparator), untyped
	ColorsFormat = "nmb-colors/1"
	// ThemeLimit is the byte limit of a theme file (P-09 4.4).
	ThemeLimit = 2048
	// TokensVersion is the token set's version (the "tokens" member).
	TokensVersion = 1
	maxString     = 64
	maxDepth      = 3
	maxIssues     = 8
	// NameMax and IDMax are the longest name and id (P-09 4.3).
	NameMax = 48
	IDMax   = 32
)

// Token indexes, in table order (the order of app.css :root).
const (
	TokBg = iota
	TokSurface
	TokSurfaceAlt
	TokBorder
	TokFieldBorder
	TokText
	TokTextMuted
	TokAccent
	TokOnAccent
	TokFocus
	TokOk
	TokWarn
	TokFail
	TokInfo
	TokSkeleton
	NumTokens
)

// TokenNames are the member names of "colors" and the CSS variable names after "--nmb-".
func TokenNames() [NumTokens]string {
	return [NumTokens]string{"bg", "surface", "surface_alt", "border", "field_border", "text", "text_muted",
		"accent", "on_accent", "focus", "ok", "warn", "fail", "info", "skeleton"}
}

// RGB is one opaque colour.
type RGB [3]uint8

// Theme is an accepted theme: only checked values.
type Theme struct {
	ID, Name, Version string
	// Licence is the number of the licence in Licences (from 1); 0 = not stated.
	Licence uint8
	Colors  [NumTokens]RGB
	// Package is true for a theme package (PackageFormat); the members below are its own.
	Package bool
	// Layout, Density and Icons are indexes into Layouts, Densities and IconSets.
	Layout, Density, Icons uint8
	// CSS is the canonical style sheet (CanonCSS).
	CSS string
}

// Layouts are the frames the shell offers (class nmb-layout-<word> on the html element):
// side, the menu as a column on the left; top, the menu as a bar under the header.
func Layouts() []string { return []string{"side", "top"} }

// Densities are the spacings (class nmb-density-<word>).
func Densities() []string { return []string{"normal", "compact", "roomy"} }

// IconSets are the menu icon sets drawn by the shell's own sheet (class nmb-icons-<word>).
func IconSets() []string { return []string{"none", "line", "solid"} }

// Word is list[i]; "" outside the list.
func Word(list []string, i uint8) string {
	if int(i) >= len(list) {
		return ""
	}
	return list[i]
}

func index(list []string, s string) (uint8, bool) {
	for i, w := range list {
		if w == s {
			return uint8(i), true
		}
	}
	return 0, false
}

// Licences is the closed list of licence ids (P-09 4.3); the number of an id is its index + 1.
func Licences() []string {
	return []string{"MIT", "Apache-2.0", "BSD-2-Clause", "BSD-3-Clause", "ISC", "0BSD", "Unlicense", "CC0-1.0",
		"CC-BY-4.0", "CC-BY-SA-4.0", "MPL-2.0", "GPL-2.0-only", "GPL-2.0-or-later", "GPL-3.0-only", "GPL-3.0-or-later"}
}

// LicenceID is the id of a licence number; "" for 0 or a number outside the list.
func LicenceID(n uint8) string {
	l := Licences()
	if n == 0 || int(n) > len(l) {
		return ""
	}
	return l[n-1]
}

func licenceNumber(s string) uint8 {
	for i, id := range Licences() {
		if id == s {
			return uint8(i + 1)
		}
	}
	return 0
}

// reserved ids (P-09 4.3): built-in words and the Python theme ids that fit the grammar.
func reserved(id string) bool {
	switch id {
	case "amoled", "active", "off", "basic", "default", "none", "builtin", "prtd", "proudride", "asuswrt", "ndefault":
		return true
	}
	return IsBuiltInID(id)
}

// BuiltInIDs are the ids of the box's own theme packages (package internal/addons/builtin).
func BuiltInIDs() []string { return []string{"classic-router", "gaming-router"} }

// IsBuiltInID: id is one of BuiltInIDs.
func IsBuiltInID(id string) bool {
	_, ok := index(BuiltInIDs(), id)
	return ok
}

// ValidID is the id grammar of P-09 4.3 (a lower-case letter, then up to 31 of a-z 0-9 -), not reserved.
func ValidID(s string) bool { return !reserved(s) && validIDGrammar(s) }

func validIDGrammar(s string) bool {
	if len(s) == 0 || len(s) > IDMax || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

func isAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// ValidName is the name grammar of P-09 4.3: 1 to 48 characters; starts with a letter or digit;
// letters, digits, . _ - + ( ) and inner spaces; no space at the end.
func ValidName(s string) bool {
	if len(s) == 0 || len(s) > NameMax || !isAlnum(s[0]) || s[len(s)-1] == ' ' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !isAlnum(c) && c != ' ' && c != '.' && c != '_' && c != '-' && c != '+' && c != '(' && c != ')' {
			return false
		}
	}
	return true
}

// ValidVersion is 1*3DIGIT *2("." 1*3DIGIT).
func ValidVersion(s string) bool {
	parts, run := 1, 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c >= '0' && c <= '9':
			run++
			if run > 3 {
				return false
			}
		case c == '.' && run > 0:
			parts, run = parts+1, 0
			if parts > 3 {
				return false
			}
		default:
			return false
		}
	}
	return run > 0
}

// parseColour reads "#" 6HEXDIG (either case).
func parseColour(s string) (RGB, bool) {
	var c RGB
	if len(s) != 7 || s[0] != '#' {
		return c, false
	}
	for i := 0; i < 3; i++ {
		hi, ok1 := hexVal(s[1+2*i])
		lo, ok2 := hexVal(s[2+2*i])
		if !ok1 || !ok2 {
			return c, false
		}
		c[i] = hi<<4 | lo
	}
	return c, true
}

func hexVal(c byte) (uint8, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

// Hex is the colour as "#rrggbb", lower case.
func (c RGB) Hex() string {
	const digits = "0123456789abcdef"
	b := []byte{'#', 0, 0, 0, 0, 0, 0}
	for i := 0; i < 3; i++ {
		b[1+2*i], b[2+2*i] = digits[c[i]>>4], digits[c[i]&15]
	}
	return string(b)
}
