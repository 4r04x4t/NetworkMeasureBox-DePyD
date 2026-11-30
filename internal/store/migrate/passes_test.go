package migrate

import (
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// testAddr mirrors netaddr.py's global_ip / is_local_ip closely enough for the vector rows, which
// hold no CGNAT address (C-05 owns the real rules; the passes take them as dependencies).
func testAddr() AddrRules {
	doc := []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("2001:db8::/32")}
	inDoc := func(a netip.Addr) bool {
		for _, p := range doc {
			if p.Contains(a) {
				return true
			}
		}
		return false
	}
	local := func(a netip.Addr) bool { return a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLoopback() }
	return AddrRules{
		IsGlobal: func(s string) bool {
			a, err := netip.ParseAddr(s)
			return err == nil && (inDoc(a) || !(local(a) || a.IsUnspecified()))
		},
		IsLocal: func(s string) bool {
			a, err := netip.ParseAddr(s)
			return err == nil && !inDoc(a) && local(a)
		},
	}
}

func cellOf(t *testing.T, raw json.RawMessage) Value {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	switch x := v.(type) {
	case nil:
		return NullV()
	case string:
		return TextV(x)
	case map[string]any:
		f, err := strconv.ParseFloat(x["f"].(string), 64)
		if err != nil {
			t.Fatal(err)
		}
		return FloatV(f)
	}
	if i, err := strconv.ParseInt(string(raw), 10, 64); err == nil {
		return IntV(i)
	}
	f, _ := strconv.ParseFloat(string(raw), 64)
	return FloatV(f)
}

// correctionVector is one vector of spec/vectors/db/corrections.json: a speedtest row (column to
// cell) and Python's output of the passes a, b and c for it.
type correctionVector struct {
	ID    string
	Input struct {
		Row map[string]json.RawMessage
	}
	Expect struct {
		Output map[string]json.RawMessage
	}
}

func loadVectors(t *testing.T) []correctionVector {
	var spec struct {
		Area, Op string
		Vectors  []correctionVector
	}
	b, err := os.ReadFile(filepath.Join(vectorDir(), "corrections.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &spec); err != nil {
		t.Fatal(err)
	}
	if spec.Area != "db" || spec.Op != "corrections" || len(spec.Vectors) == 0 {
		t.Fatalf("corrections.json: area %q op %q, %d vectors", spec.Area, spec.Op, len(spec.Vectors))
	}
	return spec.Vectors
}

func rowOf(t *testing.T, cells map[string]json.RawMessage) Row {
	row := Row{}
	for c, raw := range cells {
		row[c] = cellOf(t, raw)
	}
	return row
}

func encode(chs []Change) [][]*string {
	out := [][]*string{}
	for _, ch := range chs {
		f, why := ch.Field, ch.Reason
		out = append(out, []*string{&f, strPtr(ch.Old), strPtr(ch.New), &why})
	}
	return out
}

func strPtr(v Value) *string {
	if s, ok := v.Str(); ok {
		return &s
	}
	return nil
}

// T-MIG-8 (C02-R06, C02-R07): passes A, B and C give Python's (field, str(old), str(new), reason)
// list, in order, for every vector row; a Python TypeError is ErrNotNumber.
func TestPassesGolden(t *testing.T) {
	vectors, a := loadVectors(t), testAddr()
	passes := map[string]func(Row) ([]Change, error){
		"a": func(r Row) ([]Change, error) { return PassA(r, a) },
		"b": func(r Row) ([]Change, error) { return PassB(r, a) },
		"c": PassC,
	}
	for _, v := range vectors {
		id, want := v.ID, v.Expect.Output
		if len(want) != len(passes) {
			t.Fatalf("%s: expect.output has %d passes, want %d", id, len(want), len(passes))
		}
		for name, fn := range passes {
			got, err := fn(rowOf(t, v.Input.Row))
			var gotJSON []byte
			if errors.Is(err, ErrNotNumber) {
				gotJSON, _ = json.Marshal("TypeError")
			} else if err != nil {
				t.Fatalf("%s pass %s: %v", id, name, err)
			} else {
				gotJSON, _ = json.Marshal(encode(got))
			}
			if !jsonEqual(t, gotJSON, want[name]) {
				t.Errorf("%s pass %s:\n got %s\nwant %s", id, name, gotJSON, want[name])
			}
		}
	}
}

func jsonEqual(t *testing.T, a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		t.Fatalf("bad json %s / %s", a, b)
	}
	ax, _ := json.Marshal(x)
	by, _ := json.Marshal(y)
	return string(ax) == string(by)
}

// Brief 2.10: the old value of pass A's two direct items is NULL, also when bound_ip was ”.
func TestPassADirectOldIsNull(t *testing.T) {
	r := Row{"engine": TextV("iperf3"), "client_ip": TextV("127.0.0.5"), "bound_ip": TextV(""),
		"ping_us": IntV(2675), "up_bps": IntV(1), "up_loaded_lat_ms": NullV()}
	got, err := PassA(r, testAddr())
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, ch := range got {
		if ch.Field == "bound_ip" || ch.Field == "up_loaded_lat_ms" {
			n++
			if !ch.Old.IsNull() {
				t.Errorf("%s old = %+v, want NULL", ch.Field, ch.Old)
			}
		}
	}
	if n != 2 {
		t.Fatalf("direct items %d, want 2: %+v", n, got)
	}
}

func TestPassNeedsAddrRules(t *testing.T) {
	if _, err := PassA(Row{}, AddrRules{}); !errors.Is(err, ErrNoAddrRules) {
		t.Fatal(err)
	}
	if _, err := PassB(Row{}, AddrRules{}); !errors.Is(err, ErrNoAddrRules) {
		t.Fatal(err)
	}
}

func TestEqualPython(t *testing.T) {
	cases := []struct {
		a, b Value
		want bool
	}{
		{IntV(0), FloatV(0), true}, {IntV(1), FloatV(1.5), false}, {IntV(1), TextV("1"), false},
		{NullV(), NullV(), true}, {NullV(), IntV(0), false}, {IntV(1 << 53), FloatV(1 << 53), true},
		{IntV(1<<53 + 1), FloatV(1 << 53), false}, {IntV(-1), FloatV(twoTo63), false},
	}
	for _, c := range cases {
		if Equal(c.a, c.b) != c.want || Equal(c.b, c.a) != c.want {
			t.Errorf("Equal(%+v, %+v) want %v", c.a, c.b, c.want)
		}
	}
}

func FuzzPasses(f *testing.F) {
	f.Add("cloudflare", "{\"engine\":\"rtr-nettest\"}", int64(15000), 12.5, "127.0.0.1:5201")
	f.Add("iperf3", "[]", int64(0), 0.0, "")
	f.Fuzz(func(t *testing.T, eng, raw string, ping int64, lat float64, host string) {
		r := Row{"engine": TextV(eng), "raw_json": TextV(raw), "ping_us": IntV(ping), "ts": IntV(ping),
			"down_loaded_lat_ms": FloatV(lat), "up_loaded_lat_ms": NullV(), "bufferbloat_grade": TextV("A"),
			"server_host": TextV(host), "client_ip": TextV(host), "bound_ip": TextV(""), "colo": TextV(host),
			"client_ip_source": NullV(), "server_location": TextV(raw), "up_bps": IntV(1), "status": TextV("ok")}
		for _, fn := range []func() ([]Change, error){
			func() ([]Change, error) { return PassA(r, testAddr()) },
			func() ([]Change, error) { return PassB(r, testAddr()) },
			func() ([]Change, error) { return PassC(r) },
		} {
			checkChanges(t, r, fn)
		}
	})
}

func checkChanges(t *testing.T, r Row, fn func() ([]Change, error)) {
	t.Helper()
	chs, err := fn()
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range chs {
		if Equal(ch.Old, ch.New) || !r.Has(ch.Field) && ch.Field != "bound_ip" {
			t.Fatalf("no-op or foreign change %+v", ch)
		}
	}
}

// C02-R06: raw_json is read as Python's json.loads reads it, with NaN, Infinity and -Infinity
// outside strings; inside strings they stay text, and Python's misplaced forms stay invalid.
func TestDecodeRawPythonConstants(t *testing.T) {
	cases := []struct {
		raw  string
		key  string
		want any
	}{
		{`{"a": NaN, "b": 1}`, "a", nil}, {`{"a": [Infinity, -Infinity]}`, "a", []any{nil, nil}},
		{`{"a": "x\" NaN -Infinity\\", "b": NaN}`, "a", `x" NaN -Infinity\`},
		{`{"a": -NaN}`, "a", "absent"}, {`{"a": 1NaN}`, "a", "absent"}, {`{"a": NaNa}`, "a", "absent"},
	}
	for _, c := range cases {
		got, ok := decodeRaw(TextV(c.raw))[c.key]
		if !ok {
			got = "absent"
		}
		if g, w := fmtAny(got), fmtAny(c.want); g != w {
			t.Errorf("%s: %s = %s, want %s", c.raw, c.key, g, w)
		}
	}
}

func fmtAny(v any) string { b, _ := json.Marshal(v); return string(b) }
