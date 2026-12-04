package speedconf

import (
	"errors"
	"math"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"nmb/internal/config/schema"
)

// The read forms of the types of F-04a 3.3 that the speed keys use. Each check returns the
// value's canonical text or the code of 3.9.1 that refuses it; nothing is clamped or fixed up.

// errCode carries a refusal code.
type errCode string

func (e errCode) Error() string { return string(e) }

// The refusal codes of a value (F-04a 3.9.1).
const (
	codeType  errCode = "type"
	codeRange errCode = "range"
	codeEnum  errCode = "enum"
	codeItems errCode = "items"
	codeLong  errCode = "too_long"
)

// noControl: no type admits a control character (U+0000-U+001F, U+007F-U+009F) or a line break.
func noControl(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r >= 0x7f && r <= 0x9f })
}

func parseBool(s string) (bool, error) {
	switch strings.ToLower(s) {
	case "1", "yes", "true", "on":
		return true, nil
	case "0", "no", "false", "off":
		return false, nil
	}
	return false, codeType
}

// parseInt: optional sign, ASCII digits only, 64-bit, then the row's limits.
func parseInt(s string, k schema.Key) (int64, error) {
	digits := stripSign(s)
	if digits == "" || strings.ContainsFunc(digits, func(r rune) bool { return r < '0' || r > '9' }) {
		return 0, codeType
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, codeRange
	}
	if !inBounds(float64(n), k) {
		return 0, codeRange
	}
	return n, nil
}

// parsePort is an int in 1..65535 narrowed by the row.
func parsePort(s string, k schema.Key) (int64, error) {
	n, err := parseInt(s, k)
	if err != nil {
		return 0, err
	}
	if n < 1 || n > math.MaxUint16 {
		return 0, codeRange
	}
	return n, nil
}

// parseFloat: optional sign, ASCII digits, optional ".digits", optional exponent; no nan or inf.
func parseFloat(s string, k schema.Key) (float64, error) {
	if !floatForm(s) {
		return 0, codeType
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return 0, codeRange
	}
	if !inBounds(f, k) {
		return 0, codeRange
	}
	return f, nil
}

func floatForm(s string) bool {
	s = stripSign(s)
	mant, exp, hasExp := strings.Cut(strings.ToLower(s), "e")
	whole, frac, hasDot := strings.Cut(mant, ".")
	if whole == "" || !allDigits(whole) || hasDot && (frac == "" || !allDigits(frac)) {
		return false
	}
	if hasExp {
		exp = stripSign(exp)
		return exp != "" && allDigits(exp)
	}
	return true
}

// stripSign removes one leading "+" or "-".
func stripSign(s string) string {
	if s != "" && (s[0] == '+' || s[0] == '-') {
		return s[1:]
	}
	return s
}

func allDigits(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r < '0' || r > '9' })
}

func inBounds(v float64, k schema.Key) bool {
	return (!k.Min.Set || v >= k.Min.Value) && (!k.Max.Set || v <= k.Max.Value)
}

// parseEnum: one of the row's words, any case; "" where the row allows it empty.
func parseEnum(s string, k schema.Key) (string, error) {
	if s == "" && k.EmptyAllowed {
		return "", nil
	}
	w := strings.ToLower(s)
	for _, a := range k.Aliases {
		if a.From == w {
			w = a.To
		}
	}
	if slices.Contains(k.Allowed, w) {
		return w, nil
	}
	return "", codeEnum
}

// maxHostLen is the longest DNS name (RFC 1035), the trailing dot not counted.
const maxHostLen = 253

// parseHost: a DNS name (labels of 1-63 letters, digits and "-", not starting or ending with "-";
// at most 253; one trailing dot allowed) or an IP literal without a zone; lower case. Never "-".
func parseHost(s string) (string, error) {
	if ip, err := netip.ParseAddr(s); err == nil {
		if ip.Zone() != "" {
			return "", codeType
		}
		return ip.String(), nil
	}
	name := strings.TrimSuffix(strings.ToLower(s), ".")
	if name == "" || len(name) > maxHostLen {
		return "", codeType
	}
	for _, label := range strings.Split(name, ".") {
		if !hostLabel(label) {
			return "", codeType
		}
	}
	return strings.ToLower(s), nil
}

func hostLabel(l string) bool {
	if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
		return false
	}
	return !strings.ContainsFunc(l, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-')
	})
}

// parseHostPort: host, host:port, [v6]:port, or a bare IPv6 literal.
func parseHostPort(s string) (string, error) {
	if ip, err := netip.ParseAddr(s); err == nil && ip.Is6() {
		return parseHost(s)
	}
	if strings.HasPrefix(s, "[") {
		ap, err := netip.ParseAddrPort(s)
		if err != nil || ap.Port() == 0 || ap.Addr().Zone() != "" || !ap.Addr().Is6() {
			return "", codeType
		}
		return ap.String(), nil
	}
	host, port, hasPort := strings.Cut(s, ":")
	h, err := parseHost(host)
	if err != nil {
		return "", err
	}
	if !hasPort {
		return h, nil
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 || !allDigits(port) {
		return "", codeType
	}
	return h + ":" + port, nil
}

// parseList: items split at the row's separators (default "," and ";") and at white space, trimmed, empty items dropped, at most the
// row's bytes. Where the row says "drop", a bad item and every item after the row's item limit
// are dropped (dropped counts them); elsewhere either makes the whole value invalid.
func parseList(s string, k schema.Key, item func(string) (string, error)) (out []string, dropped int, err error) {
	if k.MaxLen > 0 && len(s) > k.MaxLen {
		return nil, 0, codeLong
	}
	seps := strings.Join(k.Separators, "")
	if seps == "" {
		seps = ",;" // value.DefaultSeparators; white space separates too (SCHEDFIX2)
	}
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(seps, r) || unicode.IsSpace(r) }) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		v, ierr := item(part)
		if ierr != nil {
			if k.UnknownItems != "drop" {
				return nil, 0, ierr
			}
			dropped++
			continue
		}
		out = append(out, v)
	}
	if k.MaxItems > 0 && len(out) > k.MaxItems {
		if k.UnknownItems != "drop" {
			return nil, 0, codeItems
		}
		// round 3, N3 (keys.json, O-F04-149): the first MaxItems valid items are kept, the rest
		// dropped with the invalid ones
		dropped += len(out) - k.MaxItems
		out = out[:k.MaxItems]
	}
	return out, dropped, nil
}

// codeOf is the code of a refusal.
func codeOf(err error) string {
	var c errCode
	if errors.As(err, &c) {
		return string(c)
	}
	return string(codeType)
}
