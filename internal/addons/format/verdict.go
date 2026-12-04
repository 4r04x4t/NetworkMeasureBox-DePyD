package format

import (
	"errors"
	"strconv"
	"strings"
)

// The checker's verdict (P-09 5.2), for a theme:
//
//	verdict  = "nmb-verdict/1" LF "theme" LF ( refused / accepted )
//	refused  = "refused" LF 1*8( code SP at LF )
//	accepted = "accepted" LF id LF name LF version LF num LF numbers LF   ; 45 numbers
//
// One spelling per value: no leading zero anywhere. The parent reads it with ReadVerdict and
// believes nothing it has not checked again.

// VerdictMax is the longest verdict the parent reads.
const VerdictMax = 4096

const verdictHead = "nmb-verdict/1"

// ErrVerdict is every verdict that fails the grammar or a re-check: one answer, check_failed.
var ErrVerdict = errors.New("addon: the checker's verdict is not valid")

// WriteVerdict is the child's answer for r.
func WriteVerdict(kind Kind, r *Result) []byte {
	var b strings.Builder
	b.WriteString(verdictHead + "\n" + string(kind) + "\n")
	if !r.Accepted() {
		b.WriteString("refused\n")
		for _, is := range r.Issues {
			b.WriteString(strconv.Itoa(int(is.Code)) + " " + strconv.Itoa(int(is.At)) + "\n")
		}
		return []byte(b.String())
	}
	t := &r.Theme
	b.WriteString("accepted\n" + t.ID + "\n" + t.Name + "\n" + t.Version + "\n" + strconv.Itoa(int(t.Licence)) + "\n")
	for i, c := range t.Colors {
		for j, v := range c {
			if i+j > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(strconv.Itoa(int(v)))
		}
	}
	b.WriteByte('\n')
	return []byte(b.String())
}

// num reads one number without a leading zero, at most max.
func num(s string, max int) (int, bool) {
	if s == "" || len(s) > 5 || (len(s) > 1 && s[0] == '0') {
		return 0, false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + int(s[i]-'0')
	}
	return n, n <= max
}

// ReadVerdict reads the child's answer for kind: the accepted theme (re-checked: grammar, id,
// name, version, licence number, every rule) or the issues (codes of the list, offsets within
// the limit). Anything else is ErrVerdict.
func ReadVerdict(kind Kind, b []byte) (Result, error) {
	if len(b) == 0 || len(b) > VerdictMax || b[len(b)-1] != '\n' || kind != KindTheme {
		return Result{}, ErrVerdict
	}
	for _, c := range b {
		if c != '\n' && (c < 0x20 || c > 0x7e) {
			return Result{}, ErrVerdict
		}
	}
	lines := strings.Split(string(b[:len(b)-1]), "\n")
	if len(lines) < 4 || lines[0] != verdictHead || lines[1] != string(kind) {
		return Result{}, ErrVerdict
	}
	switch lines[2] {
	case "refused":
		return readRefused(lines[3:])
	case "accepted":
		return readAccepted(lines[3:])
	}
	return Result{}, ErrVerdict
}

func readRefused(lines []string) (Result, error) {
	if len(lines) < 1 || len(lines) > maxIssues {
		return Result{}, ErrVerdict
	}
	var r Result
	for _, l := range lines {
		code, at, ok := strings.Cut(l, " ")
		c, ok1 := num(code, numCodes-1)
		a, ok2 := num(at, ThemeLimit)
		if !ok || !ok1 || !ok2 || c == 0 {
			return Result{}, ErrVerdict
		}
		r.Issues = append(r.Issues, Issue{Code: uint16(c), At: uint16(a)})
	}
	return r, nil
}

func readAccepted(lines []string) (Result, error) {
	if len(lines) != 5 {
		return Result{}, ErrVerdict
	}
	t := Theme{ID: lines[0], Name: lines[1], Version: lines[2]}
	lic, ok := num(lines[3], len(Licences()))
	if !ok {
		return Result{}, ErrVerdict
	}
	t.Licence = uint8(lic)
	nums := strings.Split(lines[4], " ")
	if len(nums) != 3*NumTokens {
		return Result{}, ErrVerdict
	}
	for i, s := range nums {
		v, ok := num(s, 255)
		if !ok {
			return Result{}, ErrVerdict
		}
		t.Colors[i/3][i%3] = uint8(v)
	}
	if !CheckValues(&t) {
		return Result{}, ErrVerdict
	}
	return Result{Theme: t}, nil
}
