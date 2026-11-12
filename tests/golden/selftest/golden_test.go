// Package selftest holds the Go adapter of the harness's own group "selftest" (brief F-05 5.5):
// the native side of the self-test cases and of the differential self-tests T-DIFF-1..9. It
// ports no product code; its calls mirror the planted calls of the Python driver.
package selftest

import (
	"strconv"
	"strings"
	"testing"

	"nmb/tests/golden/goldenfile"
)

const group = "selftest"

func init() { goldenfile.Register(group, adapter{}) }

type adapter struct{}

func (adapter) Accepts() (kinds, calls []string) {
	return []string{goldenfile.KindCall, goldenfile.KindText, goldenfile.KindExchange}, []string{"echo", "parse_int", "panic_now"}
}

// Run: call "panic_now" panics (T-DIFF-7); call "echo" answers {"value": args.value}; text "parse_int" reads a decimal integer of
// ASCII digits only (a refusal otherwise); an exchange is answered by echoing each frame to the
// box, the toy echo protocol of T-DIFF-6.
func (adapter) Run(in goldenfile.Input) (goldenfile.Output, error) {
	switch {
	case in.Kind == goldenfile.KindCall && in.Call == "echo":
		return goldenfile.Output{Kind: goldenfile.EncJSON, Value: map[string]any{"value": in.Args["value"]}}, nil
	case in.Kind == goldenfile.KindText && in.Call == "parse_int":
		return parseInt(string(in.Data)), nil
	case in.Kind == goldenfile.KindExchange:
		return echo(in.Frames), nil
	case in.Call == "panic_now":
		panic("planted panic of the self-test adapter (T-DIFF-7)")
	}
	return goldenfile.Output{}, goldenfile.ErrNotImplemented
}

// parseInt accepts an optional sign and ASCII digits, surrounded by ASCII white space, as
// Python's int() does for ASCII text; non-ASCII digits are refused (QB 7).
func parseInt(text string) goldenfile.Output {
	s := strings.Trim(text, " \t\n\r\f\v")
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || s == "" {
		return goldenfile.Output{Kind: goldenfile.EncNone, ErrKind: "refused"}
	}
	return goldenfile.Output{Kind: goldenfile.EncJSON, Value: n}
}

func echo(frames []goldenfile.Frame) goldenfile.Output {
	var out []goldenfile.Frame
	for _, f := range frames {
		if f.Dir == goldenfile.DirToBox {
			out = append(out, f, goldenfile.Frame{Dir: goldenfile.DirFromBox, Data: f.Data})
		}
	}
	return goldenfile.Output{Kind: goldenfile.EncNone, Frames: out}
}

func TestGolden(t *testing.T) { goldenfile.RunCases(t, group) }

func TestDifferential(t *testing.T) { goldenfile.RunDifferential(t, group) }

func TestParseIntRefusesNonASCIIDigits(t *testing.T) {
	if out := parseInt("١٢"); out.ErrKind != "refused" {
		t.Errorf("Arabic-Indic digits: %+v, want refused", out)
	}
	if out := parseInt(" -12\n"); out.ErrKind != "" || out.Value != int64(-12) {
		t.Errorf("-12: %+v", out)
	}
}
