package format

import "math"

// Issue codes of the checker (P-09 4.2), numbered from 1 in this order; the verdict carries the
// number. The list is closed: a verdict with any other number is check_failed.
const (
	CodeEmpty = iota + 1
	CodeTooLarge
	CodeBackslash
	CodeNotASCII
	CodeControlChar
	CodeSyntax
	CodeStringLength
	CodeDepth
	CodeDuplicateMember
	CodeMissingMember
	CodeType
	CodeFormat
	CodeKindMismatch
	CodeIDGrammar
	CodeIDReserved
	CodeName
	CodeVersion
	CodeLicenceID
	CodeOtherVersion
	CodeColor
	CodeUnknownMember
	CodeContrast
	CodeCSSChar
	CodeCSSWord
	CodeCSSAtRule
	CodeCSSFunction
	CodeCSSURL
	CodeLayout
	numCodes
)

// CodeWords are the codes as the API names them (index = number - 1).
func CodeWords() []string {
	return []string{"empty", "too_large", "backslash", "not_ascii", "control_char", "syntax", "string_length", "depth",
		"duplicate_member", "missing_member", "type", "format", "kind_mismatch", "id_grammar", "id_reserved", "name",
		"version", "licence_id", "other_version", "color", "unknown_member", "contrast",
		"css_char", "css_word", "css_at_rule", "css_function", "css_url", "layout"}
}

// CodeWord is the word of a code number; "" outside the list.
func CodeWord(n uint16) string {
	w := CodeWords()
	if n == 0 || int(n) > len(w) {
		return ""
	}
	return w[n-1]
}

// Issue is one finding: a code number and a byte offset into the checked bytes. It never carries
// a byte of the file (P09-R09).
type Issue struct {
	Code uint16
	At   uint16
}

// The contrast test in integers (P-09 4.6): Y in 0..K, K = 655,350,000.
const (
	lumR, lumG, lumB = 2126, 7152, 722
	lumK             = 655350000
	lumOffset        = 32767500 // 0.05 K
)

func luminance(c RGB) uint64 { return lumR*lin[c[0]] + lumG*lin[c[1]] + lumB*lin[c[2]] }

func order(a, b RGB) (hi, lo uint64) {
	ya, yb := luminance(a), luminance(b)
	if ya < yb {
		return yb + lumOffset, ya + lumOffset
	}
	return ya + lumOffset, yb + lumOffset
}

// Text45 is the 4.5:1 test, equality passes.
func Text45(a, b RGB) bool { hi, lo := order(a, b); return 2*hi >= 9*lo }

// Line3 is the 3:1 test, equality passes.
func Line3(a, b RGB) bool { hi, lo := order(a, b); return hi >= 3*lo }

// DarkScheme reports whether bg contrasts with white at least as well as with black (P-09 4.4 color-scheme).
func DarkScheme(bg RGB) bool {
	y := luminance(bg) + lumOffset
	return (lumK+lumOffset)*lumOffset >= y*y
}

// textTokens must reach 4.5:1 on bg, surface and surface_alt (they are text on all three in app.css).
func textTokens() []int {
	return []int{TokText, TokTextMuted, TokAccent, TokOk, TokWarn, TokFail, TokInfo}
}

// RuleFailures is phase E on integers, in the fixed order: each text token on the three
// backgrounds (4.5:1), on_accent on accent (4.5:1), field_border and focus on bg (3:1: they
// outline fields and show focus, WCAG 2.2 SC 1.4.11). It returns the failing token indexes, at
// most one per token, at most maxIssues. border, surface, surface_alt and skeleton have no rule
// of their own (decorative), as in the built-in look.
func RuleFailures(c *[NumTokens]RGB) []int {
	var out []int
	for _, t := range textTokens() {
		if !Text45(c[t], c[TokBg]) || !Text45(c[t], c[TokSurface]) || !Text45(c[t], c[TokSurfaceAlt]) {
			out = append(out, t)
		}
	}
	if !Text45(c[TokOnAccent], c[TokAccent]) {
		out = append(out, TokOnAccent)
	}
	for _, t := range []int{TokFieldBorder, TokFocus} {
		if !Line3(c[t], c[TokBg]) {
			out = append(out, t)
		}
	}
	if len(out) > maxIssues {
		out = out[:maxIssues]
	}
	return out
}

// CheckValues is the parent's re-check of an accepted theme (P-09 5.2 step 2 and 3): id, name,
// version, licence number and every rule, with this package's own functions.
func CheckValues(t *Theme) bool {
	return ValidID(t.ID) && ValidName(t.Name) && ValidVersion(t.Version) && int(t.Licence) <= len(Licences()) &&
		len(RuleFailures(&t.Colors)) == 0
}

// newIssue is the Issue of a code and a byte offset. Both stay below PackageLimit, which fits
// 16 bits; a value outside 0..65535 saturates rather than wraps.
func newIssue(code, at int) Issue {
	return Issue{Code: sat16(code), At: sat16(at)}
}

func sat16(v int) uint16 {
	switch {
	case v < 0:
		return 0
	case v > math.MaxUint16:
		return math.MaxUint16
	}
	return uint16(v)
}

// sat8 is a small number (a list index or a color channel, at most 255 after num) as a byte;
// a value outside 0..255 saturates rather than wraps.
func sat8(v int) uint8 {
	switch {
	case v < 0:
		return 0
	case v > math.MaxUint8:
		return math.MaxUint8
	}
	return uint8(v)
}
