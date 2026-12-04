//go:build !router

package termcolor

import (
	"bytes"
	"io"
	"strconv"
	"strings"
)

// The only escape sequences written (SGR, ECMA-48): built from the checked integers, never
// from a byte of the file or of the text that is painted.
const (
	esc     = "\x1b["
	reset   = "\x1b[0m"
	sgrBold = "1"
	sgrUL   = "4"
	// the 16 colours: 30-37 and 90-97 for text, 40-47 and 100-107 for the background.
	fgBase, fgBright, bgBase, bgBright = 30, 90, 40, 100
	brightFrom                         = 8
)

// Paint wraps text in the role's style; the text is unchanged and alone when plain or the role
// has no style at this depth.
func (p Painter) Paint(role, text string) string {
	st, ok := p.roles[role]
	if !ok {
		return text
	}
	codes := p.codes(st)
	if len(codes) == 0 {
		return text
	}
	return esc + strings.Join(codes, ";") + "m" + text + reset
}

func (p Painter) codes(st Style) []string {
	var out []string
	fg, hasFG := p.colour(st.FG, st.FG256, st.FG16, false)
	bg, hasBG := p.colour(st.BG, st.BG256, st.BG16, true)
	// bold is not sent with a colour at depth 16: many consoles show it as the bright colour.
	if st.Bold && (p.depth != Depth16 || (!hasFG && !hasBG)) {
		out = append(out, sgrBold)
	}
	if st.Underline {
		out = append(out, sgrUL)
	}
	if hasFG {
		out = append(out, fg)
	}
	if hasBG {
		out = append(out, bg)
	}
	return out
}

func (p Painter) colour(hex *string, c256, c16 *int, back bool) (string, bool) {
	if hex == nil || c256 == nil {
		return "", false
	}
	lead := "38"
	if back {
		lead = "48"
	}
	switch p.depth {
	case Depth24:
		r, _ := strconv.ParseUint((*hex)[1:3], 16, 8)
		g, _ := strconv.ParseUint((*hex)[3:5], 16, 8)
		b, _ := strconv.ParseUint((*hex)[5:7], 16, 8)
		return lead + ";2;" + strconv.FormatUint(r, 10) + ";" + strconv.FormatUint(g, 10) + ";" + strconv.FormatUint(b, 10), true
	case Depth256:
		return lead + ";5;" + strconv.Itoa(*c256), true
	}
	if c16 == nil {
		return "", false
	}
	base, bright := fgBase, fgBright
	if back {
		base, bright = bgBase, bgBright
	}
	if *c16 >= brightFrom {
		return strconv.Itoa(bright + *c16 - brightFrom), true
	}
	return strconv.Itoa(base + *c16), true
}

// StatusOut paints the plain "key: value" lines of nmbd --status: the key in the role key, the
// daemon's state as ok, warn or fail, a non-zero error count as fail. Every Write is passed on
// whole; with a plain painter the bytes are unchanged.
type StatusOut struct {
	To io.Writer
	P  Painter
}

// The daemon states (internal/status) and the roles they are shown in.
func stateRole(v string) string {
	switch v {
	case "ok":
		return "ok"
	case "starting", "degraded", "stopping":
		return "warn"
	}
	return "fail"
}

func (w StatusOut) Write(b []byte) (int, error) {
	if w.P.Plain() {
		return w.To.Write(b)
	}
	var out bytes.Buffer
	for _, line := range bytes.SplitAfter(b, []byte("\n")) {
		out.WriteString(w.line(string(line)))
	}
	if _, err := w.To.Write(out.Bytes()); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (w StatusOut) line(l string) string {
	body, nl := strings.CutSuffix(l, "\n")
	key, value, ok := strings.Cut(body, ": ")
	if !ok || key == "" || strings.ContainsAny(key, " \t") {
		return l
	}
	switch {
	case key == "daemon":
		value = w.P.Paint(stateRole(value), value)
	case key == "errors" && !strings.HasPrefix(value, "0"):
		value = w.P.Paint("fail", value)
	}
	out := w.P.Paint("key", key) + ": " + value
	if nl {
		out += "\n"
	}
	return out
}
