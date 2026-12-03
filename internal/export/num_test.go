package export

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

type numberInput struct {
	Form      string
	Value     *int64
	ValueText *string `json:"value_text"`
	Num, Den  int64
	Places    uint8
}

func (in numberInput) intValue(t *testing.T) *int64 {
	t.Helper()
	if in.ValueText == nil {
		return in.Value
	}
	v, err := strconv.ParseInt(*in.ValueText, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return &v
}

func (in numberInput) floatValue(t *testing.T) *float64 {
	t.Helper()
	if in.ValueText == nil {
		return nil
	}
	v, err := strconv.ParseFloat(*in.ValueText, 64)
	if err != nil {
		t.Fatal(err)
	}
	return &v
}

func formatNumber(t *testing.T, in numberInput) Num {
	t.Helper()
	switch in.Form {
	case "ms_from_us":
		return MsFromUs(in.intValue(t))
	case "mbps_from_bps":
		return MbpsFromBps(in.intValue(t))
	case "seconds_from_ms":
		return SecondsFromMs(in.intValue(t))
	case "percent":
		return Percent(in.Num, in.Den, in.Places)
	case "float":
		return Float(in.floatValue(t))
	case "iso_time":
		return OptISOTime(in.intValue(t))
	}
	t.Fatalf("unknown form %q", in.Form)
	return Num{}
}

// T-ROUND, T-MISSING, T-ZONE. KF-0414, KF-0034, KF-0035, KF-0407, KF-0484, REQ-RM-1153,
// REQ-RM-1154, REQ-RE-0298, REQ-CL-0152: half away from zero from integers (2675 -> 2.68), one
// rounding, no negative zero, no exponent; not measured is empty and a measured 0 is 0; every
// time states UTC with one fraction width (spec/vectors/export/number.json).
func TestKF0414_KF0034_KF0035_NumberVectors(t *testing.T) {
	forms := map[string]int{}
	for _, v := range loadVectors(t, "number", "number", 30) {
		var in numberInput
		var want struct{ Cell string }
		decode(t, v.ID, v.Input, &in)
		decode(t, v.ID, v.Expect.Output, &want)
		if got := formatNumber(t, in).String(); got != want.Cell {
			t.Errorf("%s: %q, want %q", v.ID, got, want.Cell)
		}
		forms[in.Form]++
	}
	for _, f := range []string{"ms_from_us", "mbps_from_bps", "seconds_from_ms", "percent", "float", "iso_time"} {
		if forms[f] < 3 {
			t.Errorf("form %s has %d vectors", f, forms[f])
		}
	}
}

var numberCell = regexp.MustCompile(`^(-?[0-9]+(\.[0-9]+)?)?$`)

// T-ROUND. KF-0414: over extreme stored values every number cell is empty or a plain decimal:
// no exponent, no "-0", no text, nothing that needs quoting (also on 32-bit builds: the values
// are int64 whatever the word size).
func TestKF0414_NumberCellsArePlainDecimals(t *testing.T) {
	ints := []int64{math.MinInt64, -1, 0, 1, 4, 5, 9, 10, 49, 50, 4999, 5000, 1 << 31, 1<<32 + 5, math.MaxInt64 - 1, math.MaxInt64}
	for _, v := range ints {
		for _, n := range []Num{MsFromUs(&v), MbpsFromBps(&v), SecondsFromMs(&v), Int(v), OptInt(&v),
			Percent(v, math.MaxInt64, 2), Percent(v, 1, 1), Percent(math.MaxInt64, v, 2)} {
			if !numberCell.MatchString(n.String()) || strings.HasPrefix(n.String(), "-0.0") {
				t.Errorf("value %d: cell %q", v, n)
			}
		}
	}
	floats := []float64{0, math.Copysign(0, -1), 1e-320, -1e-7, 1e21, -1e300, math.MaxFloat64, math.NaN(), math.Inf(1), math.Inf(-1)}
	for _, v := range floats {
		if n := Float(&v).String(); !numberCell.MatchString(n) || n == "-0" {
			t.Errorf("float %v: cell %q", v, n)
		}
	}
	if (Num{}).String() != "" || MsFromUs(nil).String() != "" || Float(nil).String() != "" || OptInt(nil).String() != "" ||
		OptISOTime(nil).String() != "" {
		t.Error("a value that was not measured must be an empty cell")
	}
}

var isoCell = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{3})?\+00:00$`)

// T-ZONE. REQ-RM-1154, KF-0035: every time cell states its zone (+00:00) and has no fraction or
// exactly three digits; a time without a calendar form is empty, never a wrong date.
func TestREQRM1154_KF0035_TimesCarryTheirZone(t *testing.T) {
	for _, ms := range []int64{minISOMs, -1, 0, 1, 999, 1000, 1_794_222_960_000, 1_794_222_960_120, maxISOMs} {
		if got := ISOTime(ms).String(); !isoCell.MatchString(got) {
			t.Errorf("ISOTime(%d) = %q", ms, got)
		}
	}
	for _, ms := range []int64{math.MinInt64, minISOMs - 1, maxISOMs + 1, math.MaxInt64} {
		if got := ISOTime(ms).String(); got != "" {
			t.Errorf("ISOTime(%d) = %q, want empty", ms, got)
		}
	}
	if got := ISOTime(1_794_222_960_120).String(); got != "2026-11-09T11:16:00.120+00:00" {
		t.Errorf("a trailing zero of the milliseconds is kept: %q", got)
	}
	if ZoneName != "UTC" {
		t.Errorf("ZoneName = %q", ZoneName)
	}
}
