//go:build !router

// Package termcolor is the colour of NMB's command-line text (package ADDONS-FIX; brief P-09
// 6, roadmap 6B.2): no colour by default; a colour scheme is an add-on file shipped in
// <lib>/addons/cli and chosen per user with NMB_CLI_COLORS=<id>. NO_COLOR, a stream that is not
// a terminal, TERM unset or "dumb", and JSON output always win: the output is then plain.
// Colour never carries meaning alone: the text is the same without it.
package termcolor

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
)

// The scheme file (format nmb-cli-colors/1): a closed JSON object, at most MaxSchemeBytes.
//
//	{"format": "nmb-cli-colors/1", "id": "...", "name": "...", "version": "1.0.0", "licence": "MIT",
//	 "variants": {"dark"|"light"|"any": {"<role>": {"fg": "#rrggbb", "fg256": 0-255, "fg16": 0-15,
//	   "bg": ..., "bg256": ..., "bg16": ..., "bold": bool, "underline": bool}}}}
//
// A colour is given for every depth or not at all (fg with fg256 and fg16, bg the same; fg16
// may be left out where no 16-colour value passes: that role is then plain at depth 16).
const (
	SchemeFormat   = "nmb-cli-colors/1"
	MaxSchemeBytes = 8192
	maxNameBytes   = 64
	maxRoles       = 16
)

// Roles are the closed list of roles a scheme may style.
func Roles() []string {
	return []string{"title", "selected", "heading", "accent", "key", "info", "muted", "ok", "warn", "fail"}
}

// Variants are the terminal backgrounds a scheme may serve (NMB_COLOR_BG).
func Variants() []string { return []string{"dark", "light", "any"} }

// Style is one role's look; a nil colour is none.
type Style struct {
	FG        *string `json:"fg,omitempty"`
	FG256     *int    `json:"fg256,omitempty"`
	FG16      *int    `json:"fg16,omitempty"`
	BG        *string `json:"bg,omitempty"`
	BG256     *int    `json:"bg256,omitempty"`
	BG16      *int    `json:"bg16,omitempty"`
	Bold      bool    `json:"bold,omitempty"`
	Underline bool    `json:"underline,omitempty"`
}

// Scheme is a checked scheme file.
type Scheme struct {
	Format   string                      `json:"format"`
	ID       string                      `json:"id"`
	Name     string                      `json:"name"`
	Version  string                      `json:"version"`
	Licence  string                      `json:"licence"`
	Variants map[string]map[string]Style `json:"variants"`
}

var (
	idGrammar  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	hexColour  = regexp.MustCompile(`^#[0-9a-f]{6}$`)
	versionRE  = regexp.MustCompile(`^[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}$`)
	printable  = regexp.MustCompile(`^[ -~]+$`)
	licenceIDs = map[string]bool{"MIT": true, "Apache-2.0": true, "BSD-2-Clause": true, "BSD-3-Clause": true, "CC0-1.0": true, "ISC": true}
)

// ValidID is the grammar of a scheme id (the same as a theme id).
func ValidID(s string) bool { return idGrammar.MatchString(s) }

// Refusals of a scheme file (codes only; never a byte of the file).
var (
	ErrSchemeSize   = errors.New("scheme_too_large")
	ErrSchemeSyntax = errors.New("scheme_syntax")
	ErrSchemeValue  = errors.New("scheme_value")
)

// ParseScheme reads and checks a scheme file: size, strict JSON (no unknown member, nothing
// after the object), the closed lists and every number's range.
func ParseScheme(b []byte) (Scheme, error) {
	var s Scheme
	if len(b) > MaxSchemeBytes {
		return s, ErrSchemeSize
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if dec.Decode(&s) != nil || dec.More() {
		return Scheme{}, ErrSchemeSyntax
	}
	if !s.headOK() || !s.variantsOK() {
		return Scheme{}, ErrSchemeValue
	}
	return s, nil
}

func (s *Scheme) headOK() bool {
	return s.Format == SchemeFormat && ValidID(s.ID) && len(s.Name) <= maxNameBytes && printable.MatchString(s.Name) &&
		versionRE.MatchString(s.Version) && licenceIDs[s.Licence] && len(s.Variants) > 0
}

func (s *Scheme) variantsOK() bool {
	for v, roles := range s.Variants {
		if !member(Variants(), v) || len(roles) > maxRoles {
			return false
		}
		for r, st := range roles {
			if !member(Roles(), r) || !st.ok() {
				return false
			}
		}
	}
	return true
}

// ok: each colour is complete (24-bit and 256 together; 16 only with them) and in range.
func (st Style) ok() bool {
	return colourOK(st.FG, st.FG256, st.FG16) && colourOK(st.BG, st.BG256, st.BG16)
}

func colourOK(hex *string, c256, c16 *int) bool {
	if hex == nil || c256 == nil {
		return hex == nil && c256 == nil && c16 == nil
	}
	return hexColour.MatchString(*hex) && *c256 >= 0 && *c256 <= 255 && (c16 == nil || (*c16 >= 0 && *c16 <= 15))
}

func member(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
