package speedstore

import (
	"encoding/json"
	"errors"
	"net/netip"
	"reflect"
	"strings"
	"testing"
)

// SPD1-R13: the JSON members of Row are exactly the columns of F-04b 3.5.5, in its order.
func TestColumnsAreF04b(t *testing.T) {
	typ := reflect.TypeOf(Row{})
	var names []string
	for i := range typ.NumField() {
		names = append(names, strings.Split(typ.Field(i).Tag.Get("json"), ",")[0])
	}
	if !reflect.DeepEqual(names, Columns()) {
		t.Fatalf("members %v\ncolumns %v", names, Columns())
	}
	if len(Columns()) != 54 {
		t.Fatalf("%d columns, F-04b 3.5.5 has 54", len(Columns()))
	}
}

// SPD1-R13: an unknown value is an absent member, never 0; a measured 0 is written.
func TestNullIsAbsent(t *testing.T) {
	r := Row{ID: 1, TS: 5, Trigger: "manual", Status: "skipped_busy", Engine: "iperf3", ReasonCode: str("busy"),
		BytesUp: i64(0)}
	if err := r.Prepare(); err != nil {
		t.Fatal(err)
	}
	line, err := encodeLine(r)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(line, &m); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"id": 1.0, "ts": 5.0, "trigger": "manual", "status": "skipped_busy", "engine": "iperf3",
		"reason_code": "busy", "bytes_up": 0.0}
	if !reflect.DeepEqual(m, want) {
		t.Fatalf("line %s", line)
	}
}

// SPD1-R13: codes, forms and ranges; free text cut at a rune boundary with controls replaced.
func TestPrepare(t *testing.T) {
	r := okRow(1)
	r.Error = str("a\x1bb\tc\n" + strings.Repeat("é", 600))
	r.ServerName = str(strings.Repeat("x", 300))
	if err := r.Prepare(); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(*r.Error, "a�b\tc\n") || len(*r.Error) > 1000 || !utf8Valid(*r.Error) || len(*r.ServerName) != 256 {
		t.Fatalf("error %q (%d) server_name %d", (*r.Error)[:8], len(*r.Error), len(*r.ServerName))
	}
	bad := badRows()
	for name, mut := range bad {
		r := okRow(1)
		mut(&r)
		if err := r.Prepare(); !errors.Is(err, ErrBadRow) {
			t.Errorf("%s: %v", name, err)
		}
	}
	skipped := Row{TS: 1, Trigger: "schedule", Status: "skipped_busy", Engine: "iperf3", ReasonCode: str("busy")}
	if err := skipped.Prepare(); err != nil {
		t.Fatalf("a skipped row with its reason: %v", err)
	}
	good := okRow(1)
	good.ClientIP, good.ClientIPv6, good.RawJSON = str("203.0.113.7"), str("2001:db8::7"), str(`{"intervals":[1,2]}`)
	if err := good.Prepare(); err != nil {
		t.Fatal(err)
	}
}

func utf8Valid(s string) bool { return strings.ToValidUTF8(s, "!") == s }

func FuzzDecodeLine(f *testing.F) {
	line, _ := encodeLine(okRow(7))
	f.Add(line)
	f.Add([]byte(`{"id":1,"ts":1,"trigger":"web","status":"error","engine":"rtr","error":"x"}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		row, ok := decodeLine(data)
		if !ok {
			return
		}
		again, err := encodeLine(row)
		if err != nil {
			t.Fatalf("a decoded row does not encode: %v", err)
		}
		if back, ok := decodeLine(again[:len(again)-1]); !ok || !reflect.DeepEqual(back, row) {
			t.Fatalf("round trip changed the row")
		}
	})
}

// badRows are the changes of a good row that Prepare must refuse.
func badRows() map[string]func(*Row) {
	return map[string]func(*Row){
		"trigger":       func(r *Row) { r.Trigger = "cron" },
		"status":        func(r *Row) { r.Status = "aborted" },
		"engine":        func(r *Row) { r.Engine = "speedtest" },
		"ts":            func(r *Row) { r.TS = -1 },
		"down_bps":      func(r *Row) { r.DownBps = i64(-1) },
		"streams":       func(r *Row) { r.StreamsUp = i64(0) },
		"ip_version":    func(r *Row) { r.IPVersion = i64(5) },
		"gate":          func(r *Row) { r.GateVisible = i64(2) },
		"loss":          func(r *Row) { r.LossPct = f64(101) },
		"client_ip":     func(r *Row) { r.ClientIP = str(netip.AddrFrom4([4]byte{192, 168, 1, 2}).String()) },
		"cgnat":         func(r *Row) { r.ClientIP = str(netip.AddrFrom4([4]byte{100, 64, 0, 1}).String()) },
		"client_ipv6":   func(r *Row) { r.ClientIPv6 = str("2001:DB8::1") },
		"bound_iface":   func(r *Row) { r.BoundIface = str("eth0/x") },
		"server_ip":     func(r *Row) { r.ServerIP = str("speed.test") },
		"raw_json":      func(r *Row) { r.RawJSON = str("[1]") },
		"tcp_window":    func(r *Row) { r.TCPWindow = str("85.3 KByte\x00") },
		"version":       func(r *Row) { r.NMBVersion = str(strings.Repeat("1", 41)) },
		"box_mode":      func(r *Row) { r.BoxMode = str("auto") },
		"ok reason":     func(r *Row) { r.ReasonCode = str("busy") },
		"skip measured": func(r *Row) { r.Status, r.ReasonCode = "skipped_busy", str("busy") },
		"skip no code":  func(r *Row) { r.Status, r.DownBps, r.UpBps = "skipped_busy", nil, nil },
		"error no code": func(r *Row) { r.Status, r.DownBps, r.UpBps = "error", nil, nil },
		"server_name":   func(r *Row) { r.ServerName = str("a\x07b") },
		"grade":         func(r *Row) { r.BufferbloatGrade = str("E") },
	}
}
