package wire

import (
	"bytes"
	"strconv"
	"strings"
	"testing"
)

// Bodies for the bound tests and the benchmarks: one realistic family and the hostile ones, each
// built to a wanted size.

type bodyFamily struct {
	name  string
	build func(size int) []byte
}

// repeatTo builds prefix + element (+ ", " + element)... + suffix of about size bytes.
func repeatTo(size int, prefix, element, suffix string) []byte {
	var b bytes.Buffer
	b.Grow(size + len(element) + len(suffix))
	b.WriteString(prefix)
	for n := 0; b.Len()+len(element)+len(suffix)+2 <= size || n == 0; n++ {
		if n > 0 {
			b.WriteString(", ")
		}
		b.WriteString(element)
	}
	b.WriteString(suffix)
	return b.Bytes()
}

func uidPrefix1(list string) string { return `{"box_uid": "` + testUID + `", "` + list + `": [` }

// pythonRows: rows as a Python box sends them, with texts long enough that 2,000 rows fill the
// wanted size.
func pythonRows(size int) []byte {
	per := max(size/MaxSpeedtests, 700)
	text := strings.Repeat("Example text \\u00e9\\u0151 ", (per-600)/9/24+1)
	row := `{"id": 41, "ts": 1799990000000, "trigger": "schedule", "status": "ok", "engine": "ookla", "server_id": 12345, ` +
		`"server_name": "` + text + `", "server_host": "` + text + `", "server_location": "` + text + `", "down_bps": 94500000, ` +
		`"up_bps": 18800000, "ping_us": 11250, "jitter_us": 830, "loss_pct": 0.0, "down_loaded_lat_ms": 23.5, "up_loaded_lat_ms": 31.0, ` +
		`"bufferbloat_grade": "A", "connection_type": "` + text + `", "client_ip": "192.0.2.10", "client_ipv6": "2001:db8::10", ` +
		`"result_url": "` + text + `", "error": "` + text + `", "bound_iface": "` + text + `", "cycle_ts": 1799989990000, ` +
		`"duration_ms": 21500, "nmb_version": "` + text + `", "box_mode": "mode_a", "client_ip_source": "engine", ` +
		`"server_ip": "192.0.2.80", "uplink_kind": "ethernet", "isp_path": "direct_public", "setup_source": "recorded", "extra": "` + text + `"}`
	return repeatTo(size, uidPrefix1("speedtests"), row, "]}")
}

func hostileFamilies() []bodyFamily {
	unknown := "{"
	for k := 0; k < maxUnknown; k++ {
		if k > 0 {
			unknown += ", "
		}
		unknown += `"` + strings.Repeat("n", maxNameBytes-2) + strconv.Itoa(10+k) + `": 0`
	}
	unknown += "}"
	deep := strings.Repeat("[", skipDepth-1) + strings.Repeat("]", skipDepth-1)
	return []bodyFamily{
		{"python-rows", pythonRows},
		{"unknown-names", func(n int) []byte { return repeatTo(n, uidPrefix1("later"), unknown, "]}") }},
		{"nested-skipped", func(n int) []byte { return repeatTo(n, uidPrefix1("later"), deep, "]}") }},
		{"escapes", func(n int) []byte {
			return repeatTo(n, `{"box_uid": "`+testUID+`", "diagnostics": {"ts": 5, "markdown": "`, `\u0000\ud83d\ude00\ud83d`, `"}}`)
		}},
		{"invalid-utf8", func(n int) []byte {
			return repeatTo(n, `{"box_uid": "`+testUID+`", "later": "`, "\xff\xc0\xed\xa0\xf4\x90", `"}`)
		}},
		{"long-reals", func(n int) []byte {
			return repeatTo(n, uidPrefix1("speedtests"), `{"id": 1, "loss_pct": 1.00000000000000000000000000000000000001}`, "]}")
		}},
		{"addresses", func(n int) []byte {
			return repeatTo(n, uidPrefix1("speedtests"), `{"id": 1, "client_ip": "2001:db8:1111:2222:3333:4444:5555:6666"}`, "]}")
		}},
		{"skipped-elements", func(n int) []byte { return repeatTo(n, uidPrefix1("speedtests"), "0", "]}") }},
		{"corrections-text", func(n int) []byte {
			return repeatTo(n, uidPrefix1("corrections"), `{"cid": 1, "id": 41, "field": "up_loaded_lat_ms", "value": "11.0"}`, "]}")
		}},
		{"empty-names", func(n int) []byte { return repeatTo(n, uidPrefix1("later"), `{"": 0}`, "]}") }},
		{"white-space", func(n int) []byte {
			return []byte(`{"box_uid": "` + testUID + `"` + strings.Repeat(" \t\r\n", n/4) + "}")
		}},
		{"one-long-number", func(n int) []byte {
			return []byte(`{"box_uid": "` + testUID + `", "sent_at": 1` + strings.Repeat("0", n) + "}")
		}},
	}
}

// wideOpen lifts the list limits, so that a hostile body is read to its end instead of being
// refused early at a count: the bounds must hold for the scanner, not only behind the limits.
func wideOpen() Options {
	lim := Limits{Body: 1 << 30}
	for k := range lim.Rows {
		lim.Rows[k] = 1 << 30
	}
	return Options{Limits: lim, NowMs: testNow}
}

// readAll parses a body with a new decoder and reads every row; it returns how many rows were read.
func readAll(tb testing.TB, data []byte, opt Options) int {
	return readAllInto(tb, new(Ingest), data, opt)
}

// readAllInto is readAll with a decoder that is used again, as the server does per decode slot.
func readAllInto(tb testing.TB, in *Ingest, data []byte, opt Options) int {
	if r := in.Parse(data, opt); r != RefNone {
		tb.Fatalf("refused: %s", r.Code())
	}
	n := 0
	si, sr := in.Speedtests(), SpeedRow{}
	for si.Next(&sr) {
		n++
	}
	ci, c := in.Corrections(), Correction{}
	for ci.Next(&c) {
		n++
	}
	return n
}

// BenchmarkIngest8MiB: an 8 MiB body of each family, parsed and read to its last row.
func BenchmarkIngest8MiB(b *testing.B) {
	for _, fam := range hostileFamilies() {
		data := fam.build(MaxIngestBody)
		b.Run(fam.name, func(b *testing.B) {
			in := new(Ingest)
			b.SetBytes(int64(len(data)))
			b.ReportAllocs()
			for b.Loop() {
				readAllInto(b, in, data, wideOpen())
			}
		})
	}
}

// BenchmarkSmallBodies: what the server sees most: a poll and a two-row upload.
func BenchmarkSmallBodies(b *testing.B) {
	poll := []byte(`{"box_uid": "` + testUID + `", "allow_remote_control": true, "results": []}`)
	upload := pythonRows(1500)
	b.Run("poll", func(b *testing.B) {
		p := new(Poll)
		b.ReportAllocs()
		for b.Loop() {
			if r := p.Parse(poll, Options{Limits: PollLimits(), NowMs: testNow}); r != RefNone {
				b.Fatal(r.Code())
			}
		}
	})
	b.Run("poll-new-decoder", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, r := ParsePoll(poll, Options{Limits: PollLimits(), NowMs: testNow}); r != RefNone {
				b.Fatal(r.Code())
			}
		}
	})
	b.Run("upload-2-rows", func(b *testing.B) {
		in := new(Ingest)
		b.ReportAllocs()
		for b.Loop() {
			readAllInto(b, in, upload, ingestOpts())
		}
	})
}
