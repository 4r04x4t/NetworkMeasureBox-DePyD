package wire

// Adopted from the independent verifier's tests of S-13a (branch verify/S-13a at 92dff3f), split
// and cleaned for the gate. Numbers: the exact cut against arbitrary-precision arithmetic, and the edges.

import (
	"fmt"
	"math"
	"math/big"
	"strings"
	"testing"
)

// bigTrunc is the independent oracle of number.int: exact decimal value cut toward zero.
func bigTrunc(text string) (*big.Int, bool) {
	r, ok := new(big.Rat).SetString(text)
	if !ok {
		return nil, false
	}
	q := new(big.Int).Quo(r.Num(), r.Denom()) // Quo truncates toward zero
	return q, true
}

func randNumberText(r *vRand) string {
	var sb strings.Builder
	if r.Intn(3) == 0 {
		sb.WriteByte('-')
	}
	nd := 1 + r.Intn(22)
	if r.Intn(4) == 0 {
		sb.WriteByte('0')
	} else {
		sb.WriteByte("123456789"[r.Intn(9)])
		for k := 1; k < nd; k++ {
			sb.WriteByte("0123456789"[r.Intn(10)])
		}
	}
	if r.Intn(2) == 0 {
		sb.WriteByte('.')
		for k := 1 + r.Intn(20); k > 0; k-- {
			if r.Intn(3) == 0 {
				sb.WriteByte('0')
			} else {
				sb.WriteByte("0123456789"[r.Intn(10)])
			}
		}
	}
	if r.Intn(2) == 0 {
		sb.WriteByte("eE"[r.Intn(2)])
		sb.WriteString([]string{"", "+", "-"}[r.Intn(3)])
		sb.WriteString(fmt.Sprint(r.Intn([]int{3, 25, 400}[r.Intn(3)])))
	}
	return sb.String()
}

func TestVerifyCutToIntAgainstRationals(t *testing.T) {
	r := newRand(20261202)
	maxI := big.NewInt(math.MaxInt64)
	minI := new(big.Int).Neg(maxI)
	const n = 50000 // the verifier ran 300,000
	for k := 0; k < n; k++ {
		text := randNumberText(r)
		if len(text) > maxNumberBytes {
			continue
		}
		want, ok := bigTrunc(text)
		if !ok {
			t.Fatalf("oracle cannot read %q", text)
		}
		got, gok := cutToInt([]byte(text))
		fits := want.Cmp(maxI) <= 0 && want.Cmp(minI) >= 0
		if gok != fits {
			// the product may refuse values that fit int64 only if they are beyond 19 digits: none exist
			t.Fatalf("%q: ok=%v, want fits=%v (%s)", text, gok, fits, want)
		}
		if gok && big.NewInt(got).Cmp(want) != 0 {
			t.Fatalf("%q: %d, want %s", text, got, want)
		}
	}
}

// numberEdge is one number text in one member of a speed row: want nil is NULL, code a refusal.
type numberEdge struct {
	member, num string
	want        any
	code        string
}

// numberEdges is the table of TestVerifyNumberEdges.
//
//nmb:allow-long a table of cases, one line each
func numberEdges() []numberEdge {
	d39 := "0." + strings.Repeat("0", 36) + "1" // 39 bytes
	d40 := "0." + strings.Repeat("0", 37) + "1" // 40 bytes
	d41 := "0." + strings.Repeat("0", 38) + "1" // 41 bytes
	i40 := "1" + strings.Repeat("0", 14) + "." + strings.Repeat("0", 24)
	return []numberEdge{
		{"cycle_ts", "1e400", nil, ""},
		{"cycle_ts", "-0", 0.0, ""},
		{"cycle_ts", "-0.0", 0.0, ""},
		{"cycle_ts", "-0.9", 0.0, ""},
		{"cycle_ts", "-1", nil, ""},
		{"cycle_ts", "1e-400", 0.0, ""},
		{"cycle_ts", "9007199254740991", 9007199254740991.0, ""},
		{"cycle_ts", "9007199254740992", nil, ""},
		{"cycle_ts", "9007199254740991.999999999999999999999", 9007199254740991.0, ""},
		{"cycle_ts", "9.007199254740991e15", 9007199254740991.0, ""},
		{"cycle_ts", "9223372036854775807", nil, ""},
		{"cycle_ts", "9223372036854775808", nil, ""},
		{"cycle_ts", "18446744073709551616", nil, ""},
		{"cycle_ts", "18446744073709551617", nil, ""},
		{"cycle_ts", "99999999999999999999", nil, ""},
		{"cycle_ts", "1e19", nil, ""},
		{"cycle_ts", "0e999999999999999999999999999999999999", 0.0, ""},
		{"cycle_ts", "1e-99999999999999999999999999999999999", 0.0, ""},
		{"cycle_ts", "1e99999999999999999999999999999999999", nil, ""},
		{"cycle_ts", "0.0000000000000000000000000000000001e35", 10.0, ""},
		{"cycle_ts", "1e9223372036854775807", nil, ""},
		{"cycle_ts", "1e9223372036854775808", nil, ""},
		{"cycle_ts", "1e-9223372036854775809", 0.0, ""},
		{"cycle_ts", "1e18446744073709551616", nil, ""},
		{"cycle_ts", "0e18446744073709551617", 0.0, ""},
		{"cycle_ts", i40, 1e14, ""},
		{"cycle_ts", i40 + "0", nil, ""}, // 41 bytes: not converted
		{"loss_pct", d39, 1e-37, ""},
		{"loss_pct", d40, 1e-38, ""},
		{"loss_pct", d41, nil, ""},
		{"loss_pct", "1e400", nil, ""},
		{"loss_pct", "-1e400", nil, ""},
		{"loss_pct", "1e-400", 0.0, ""},
		{"loss_pct", "-1e-400", 0.0, ""},
		{"loss_pct", "-0", 0.0, ""},
		{"loss_pct", "-0.0", 0.0, ""},
		{"loss_pct", "4.9e-324", 5e-324, ""},
		{"loss_pct", "100.00000000000000000000000000000000001", 100.0, ""}, // rounds to 100: in range
		{"loss_pct", "100.00000000000001", nil, ""},
		{"loss_pct", "0x10", nil, "invalid_json"},
		{"loss_pct", "1_0", nil, "invalid_json"},
		{"loss_pct", "+1", nil, "invalid_json"},
		{"loss_pct", ".5", nil, "invalid_json"},
		{"loss_pct", "5.", nil, "invalid_json"},
		{"loss_pct", "01", nil, "invalid_json"},
		{"loss_pct", "-", nil, "invalid_json"},
		{"loss_pct", "1e", nil, "invalid_json"},
		{"loss_pct", "1e+", nil, "invalid_json"},
		{"loss_pct", "-NaN", nil, "invalid_json"},
		{"loss_pct", "+Infinity", nil, "invalid_json"},
		{"loss_pct", "Inf", nil, "invalid_json"},
		{"loss_pct", "nan", nil, "invalid_json"},
		{"loss_pct", "NaN", nil, ""},
		{"loss_pct", "Infinity", nil, ""},
		{"loss_pct", "-Infinity", nil, ""},
		{"loss_pct", "infinity", nil, "invalid_json"},
		{"loss_pct", "NaNx", nil, "invalid_json"},
		{"loss_pct", "1" + strings.Repeat("0", 5000), nil, ""},            // well-formed, far over 40 bytes
		{"cycle_ts", "1" + strings.Repeat("0", 5000) + "e-5000", nil, ""}, // value 1, text too long: NULL by number.text

	}
}

func TestVerifyNumberEdges(t *testing.T) {
	for _, c := range numberEdges() {
		out, code := vIngest(vBody(`"speedtests": [{"id": 1, "` + c.member + `": ` + c.num + `}]`))
		if code != c.code {
			t.Errorf("%s=%.60s: refusal %q, want %q", c.member, c.num, code, c.code)
			continue
		}
		if code != "" {
			continue
		}
		rows, _ := out["speedtests"].([]any)
		if len(rows) != 1 {
			t.Errorf("%s=%.60s: the row is missing", c.member, c.num)
			continue
		}
		if got, ok := rows[0].(map[string]any)[c.member]; (c.want == nil) != !ok || (ok && got != c.want) {
			t.Errorf("%s=%.60s: %v (present %v), want %v", c.member, c.num, got, ok, c.want)
		}
	}
}

// Every integer member at min-1, min, max, max+1 by its own table entry (the table is the
// product's; the expectation is the rule "in range or NULL").
func TestVerifyEveryIntegerMemberAtItsBounds(t *testing.T) {
	for _, o := range []struct {
		tab        []field
		list, need string
	}{
		{speedFields, "speedtests", `"id": 7, `}, {eventFields, "events", `"id": 7, `},
		{pingFields, "ping_hours", `"hour": 3600000, "target": "t", `},
	} {
		for _, f := range o.tab {
			if f.typ == tInt && f.name != "id" && f.name != "hour" {
				memberAtItsBounds(t, o.list, o.need, f)
			}
		}
	}
}

func memberAtItsBounds(t *testing.T, list, need string, f field) {
	t.Helper()
	for _, v := range []int64{f.min - 1, f.min, f.max, f.max + 1} {
		want := v >= f.min && v <= f.max && (f.name != "ts" || v <= vNow+FutureMs) // ts: the future rule
		body := vBody(fmt.Sprintf(`"%s": [{%s"%s": %d}]`, list, need, f.name, v))
		out, code := vIngest(body)
		rows, _ := out[list].([]any)
		if code != "" || len(rows) != 1 {
			t.Fatalf("%s: %q, %d rows", body, code, len(rows))
		}
		if got, ok := rows[0].(map[string]any)[f.name]; ok != want || (ok && got != float64(v)) {
			t.Errorf("%s=%d: got %v present=%v, want present=%v", f.name, v, got, ok, want)
		}
	}
}

// Exponents of three and more digits in an integer member: far out of range, never a small value.
func TestVerifyLongExponents(t *testing.T) {
	for _, c := range []struct {
		num  string
		want any
	}{
		{"1e100", nil}, {"5e123", nil}, {"1e19", nil}, {"1e15", 1e15}, {"1e015", 1e15}, {"1e0000000000000000000000000000000015", 1e15},
		{"1e-100", 0.0}, {"123456e-3", 123.0}, {"123456e-003", 123.0}, {"0.5e1", 5.0}, {"1e1000000", nil}, {"1e999999", nil}, {"1e1000001", nil},
		{"100e-2", 1.0}, {"1e-0", 1.0}, {"12e10", 12e10}, {"12e11", 12e11}, {"1e12", 1e12}, {"9e15", 9e15}, {"1e16", nil},
	} {
		out, code := vIngest(vBody(`"speedtests": [{"id": 1, "cycle_ts": ` + c.num + `}]`))
		if code != "" {
			t.Fatalf("%s: %s", c.num, code)
		}
		got, ok := out["speedtests"].([]any)[0].(map[string]any)["cycle_ts"]
		if (c.want == nil) != !ok || (ok && got != c.want) {
			t.Errorf("cycle_ts %s: %v (present %v), want %v", c.num, got, ok, c.want)
		}
	}
}
