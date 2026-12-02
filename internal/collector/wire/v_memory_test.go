package wire

// Adopted from the independent verifier's tests of S-13a (branch verify/S-13a at 92dff3f), split
// and cleaned for the gate. Memory: hostile families of bodies and what one body costs a decoder that is used again.

import (
	"fmt"
	"strings"
	"testing"
	"unsafe"
)

type vFamily struct {
	name  string
	build func(size int) []byte
}

func vRepeat(size int, prefix, el, suffix string) []byte {
	var sb strings.Builder
	sb.Grow(size + len(el))
	sb.WriteString(prefix)
	first := true
	for sb.Len()+len(el)+len(suffix)+1 <= size {
		if !first {
			sb.WriteByte(',')
		}
		first = false
		sb.WriteString(el)
	}
	sb.WriteString(suffix)
	return []byte(sb.String())
}

func vFamilies() []vFamily {
	n63 := strings.Repeat("n", 63)
	var worstNames strings.Builder // 32 unknown names of 64 bytes that differ only in the last byte
	for k := 0; k < 32; k++ {
		if k > 0 {
			worstNames.WriteByte(',')
		}
		fmt.Fprintf(&worstNames, `"%s%c":0`, n63, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef"[k])
	}
	pre := `{"box_uid":"` + vUID + `",`
	deep := strings.Repeat("[", 7) + strings.Repeat("]", 7)
	deepObj := strings.Repeat(`{"a":`, 6) + `{}` + strings.Repeat("}", 6)
	return []vFamily{
		{"rows of 32 worst unknown names", func(n int) []byte { return vRepeat(n, pre+`"speedtests":[`, `{`+worstNames.String()+`}`, `]}`) }},
		{"skipped objects of worst names", func(n int) []byte { return vRepeat(n, pre+`"z":[`, `{`+worstNames.String()+`}`, `]}`) }},
		{"unknown list of 0", func(n int) []byte { return vRepeat(n, pre+`"z":[`, `0`, `]}`) }},
		{"unknown list of {}", func(n int) []byte { return vRepeat(n, pre+`"z":[`, `{}`, `]}`) }},
		{"unknown list of empty strings", func(n int) []byte { return vRepeat(n, pre+`"z":[`, `""`, `]}`) }},
		{"unknown list of one-member objects", func(n int) []byte { return vRepeat(n, pre+`"z":[`, `{"":0}`, `]}`) }},
		{"empty rows", func(n int) []byte { return vRepeat(n, pre+`"speedtests":[`, `{}`, `]}`) }},
		{"non-object elements", func(n int) []byte { return vRepeat(n, pre+`"corrections":[`, `0`, `]}`) }},
		{"deep arrays", func(n int) []byte { return vRepeat(n, pre+`"z":[`, deep, `]}`) }},
		{"deep objects", func(n int) []byte { return vRepeat(n, pre+`"z":[`, deepObj, `]}`) }},
		{"corrections with long values", func(n int) []byte {
			return vRepeat(n, pre+`"corrections":[`, `{"id":1,"field":"error","value":"`+strings.Repeat("v", 4000)+`"}`, `]}`)
		}},
		{"corrections with number text", func(n int) []byte {
			return vRepeat(n, pre+`"corrections":[`, `{"id":1,"field":"loss_pct","value":"0.00000000000000000000000000000000000001"}`, `]}`)
		}},
		{"corrections with deep values", func(n int) []byte {
			return vRepeat(n, pre+`"corrections":[`, `{"id":1,"field":"error","value":`+deep+`}`, `]}`)
		}},
		{"escapes", func(n int) []byte { return vRepeat(n, pre+`"z":["`, ue(`~ud83d~ude00~u0000~ud800~n`), `"]}`)[:0:0] }},
		{"one huge string of escapes", func(n int) []byte {
			return []byte(pre + `"diagnostics":{"ts":1,"markdown":"` + strings.Repeat(`é`, (n-80)/6) + `"}}`)
		}},
		{"one huge string of bad bytes", func(n int) []byte {
			return []byte(pre + `"diagnostics":{"ts":1,"markdown":"` + strings.Repeat("\xff", n-80) + `"}}`)
		}},
		{"long numbers", func(n int) []byte { return vRepeat(n, pre+`"z":[`, strings.Repeat("9", 5000), `]}`) }},
		{"reals of 40 bytes in rows", func(n int) []byte {
			return vRepeat(n, pre+`"speedtests":[`, `{"id":1,"loss_pct":0.00000000000000000000000000000000000001}`, `]}`)
		}},
		{"addresses", func(n int) []byte {
			return vRepeat(n, pre+`"speedtests":[`, `{"id":1,"client_ip":"2001:0db8:0000:0000:0000:0000:0000:0001","server_ip":"0:0:0:0:0:0:0:0"}`, `]}`)
		}},
		{"white space", func(n int) []byte { return []byte(pre + strings.Repeat(" \t\n\r", (n-60)/4) + `"z":1}`) }},
	}
}

func vWide() Options {
	return Options{Limits: Limits{Body: 64 << 20, Rows: [NumKinds]int{1 << 30, 1 << 30, 1 << 30, 1 << 30, 1 << 30}}, NowMs: vNow}
}

func vReadAll(in *Ingest, data []byte) (Refusal, int) {
	r := in.Parse(data, vWide())
	if r != RefNone {
		return r, 0
	}
	n := 0
	si, sr := in.Speedtests(), SpeedRow{}
	for si.Next(&sr) {
		n++
	}
	pi, pr := in.PingHours(), PingHour{}
	for pi.Next(&pr) {
		n++
	}
	ei, er := in.Events(), Event{}
	for ei.Next(&er) {
		n++
	}
	ci, c := in.Corrections(), Correction{}
	for ci.Next(&c) {
		n++
	}
	return r, n
}

// Memory: the stated size of a decoder, and what one body costs a decoder that is used again.
func TestVerifyMemoryBounds(t *testing.T) {
	t.Logf("sizeof Ingest %d, Poll %d, scanner %d, Stats %d (int is %d bytes)", unsafe.Sizeof(Ingest{}), unsafe.Sizeof(Poll{}),
		unsafe.Sizeof(scanner{}), unsafe.Sizeof(Stats{}), unsafe.Sizeof(int(0)))
	if unsafe.Sizeof(Ingest{}) > 48<<10 || unsafe.Sizeof(Poll{}) > 48<<10 {
		t.Errorf("a decoder is over the 48 KiB the package states")
	}
	in := new(Ingest)
	worst, worstName := 0.0, ""
	for _, fam := range vFamilies() {
		data := fam.build(1 << 18)
		if len(data) == 0 {
			continue
		}
		bytesAlloc, objects := allocated(func() { vReadAll(in, data) })
		ratio := float64(bytesAlloc) / float64(len(data))
		t.Logf("%-34s %8d bytes in %6d objects for %d body bytes (%.3f per byte)", fam.name, bytesAlloc, objects, len(data), ratio)
		if ratio > worst {
			worst, worstName = ratio, fam.name
		}
		if bytesAlloc > 64+3*uint64(len(data)) {
			t.Errorf("%s: over the stated 3n", fam.name)
		}
	}
	// the densest garbage the verifier could build: the shortest element that holds a real of 33 bytes
	for _, el := range []string{
		`{"id":1,"loss_pct":` + strings.Repeat("1", 33) + `}`,
		`{"id":1,"field":"loss_pct","value":` + strings.Repeat("1", 33) + `}`,
		`{"id":1,"loss_pct":` + strings.Repeat("1", 33) + `,"down_loaded_lat_ms":` + strings.Repeat("1", 33) + `,"up_loaded_lat_ms":` + strings.Repeat("1", 33) + `}`,
	} {
		list := "speedtests"
		if strings.Contains(el, "field") {
			list = "corrections"
		}
		data := vRepeat(1<<18, `{"box_uid":"`+vUID+`","`+list+`":[`, el, `]}`)
		bytesAlloc, objects := allocated(func() { vReadAll(in, data) })
		ratio := float64(bytesAlloc) / float64(len(data))
		t.Logf("dense reals (%d-byte element): %d bytes in %d objects, %.3f per body byte", len(el), bytesAlloc, objects, ratio)
		if ratio > worst {
			worst, worstName = ratio, "dense reals"
		}
		if ratio >= 3 {
			t.Errorf("garbage ratio %.3f is not under the stated 3n", ratio)
		}
	}
	t.Logf("worst garbage ratio: %.3f bytes allocated per body byte (%s)", worst, worstName)
}

// A fresh ParseIngest allocates the decoder and the box id, nothing per row.
func TestVerifyAllocationsDoNotGrowWithRows(t *testing.T) {
	row := `{"id":1,"ts":1,"trigger":"web","server_name":"` + strings.Repeat("s", 512) + `","error":"é\n","client_ip":"192.0.2.1","client_ipv6":"2001:db8::1","loss_pct":0.5,"box_mode":"mode_a","zz":[1,{"a":"b"}]}`
	for _, n := range []int{1, 100, 2000} {
		var data []byte
		var sb strings.Builder
		sb.WriteString(`{"box_uid":"` + vUID + `","speedtests":[`)
		for k := 0; k < n; k++ {
			if k > 0 {
				sb.WriteByte(',')
			}
			sb.WriteString(row)
		}
		sb.WriteString(`]}`)
		data = []byte(sb.String())
		in := new(Ingest)
		_, objects := allocated(func() { vReadAll(in, data) })
		if objects > 1 {
			t.Errorf("%d rows: %d objects allocated by a decoder used again, want 1 (the box id)", n, objects)
		}
	}
}
