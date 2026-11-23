package proto

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// T-04: the cookie is 36 characters of upstream's alphabet and a NUL, from the injected source.
func TestCookieForm(t *testing.T) {
	n := byte(0)
	fill := func(p []byte) error {
		for i := range p {
			p[i] = n
			n++
		}
		return nil
	}
	c, err := NewCookie(fill)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Valid() || c[CookieSize-1] != 0 {
		t.Fatalf("cookie %q not valid", c[:])
	}
	if got, want := string(c[:4]), "abcd"; got != want {
		t.Errorf("cookie starts %q, want %q (byte modulo 32 into the alphabet)", got, want)
	}
	if string(c[26:32]) != "234567" {
		t.Errorf("cookie %q: the digits of the alphabet", c[:])
	}
	if _, err := NewCookie(func([]byte) error { return errors.New("no entropy") }); err == nil {
		t.Errorf("a failed random source made a cookie")
	}
}

func TestCookieValid(t *testing.T) {
	var c Cookie
	copy(c[:], strings.Repeat("a", 36))
	if !c.Valid() {
		t.Errorf("a valid cookie refused")
	}
	c[3] = '1'
	if c.Valid() {
		t.Errorf("a cookie with '1' accepted")
	}
	c[3], c[36] = 'a', 'x'
	if c.Valid() {
		t.Errorf("a cookie without the NUL accepted")
	}
}

// T-05: frames are a 4-byte big-endian length and the body; zero, over-limit and short frames
// are refused.
func TestFrames(t *testing.T) {
	var b bytes.Buffer
	if err := WriteFrame(&b, []byte(`{"a":1}`)); err != nil {
		t.Fatal(err)
	}
	if got := b.Bytes()[:4]; !bytes.Equal(got, []byte{0, 0, 0, 7}) {
		t.Errorf("header %x, want 00000007 (big-endian)", got)
	}
	body, err := ReadFrame(&b, 7)
	if err != nil || string(body) != `{"a":1}` {
		t.Errorf("read back %q, %v", body, err)
	}
	for name, in := range map[string][]byte{
		"zero":  {0, 0, 0, 0},
		"over":  {0, 0, 0, 9, '{', '}'},
		"short": {0, 0, 0, 4, '{', '}'},
		"none":  {0, 0},
	} {
		if _, err := ReadFrame(bytes.NewReader(in), 8); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := WriteFrame(io.Discard, nil); err == nil {
		t.Errorf("an empty frame was written")
	}
}

func TestStates(t *testing.T) {
	for _, b := range []byte{1, 2, 4, 9, 10, 11, 12, 13, 14, 15, 16, 0xff, 0xfe} {
		if s, err := ReadState(bytes.NewReader([]byte{b})); err != nil || s.Byte() != b {
			t.Errorf("byte %#x: %v %v", b, s, err)
		}
	}
	for _, b := range []byte{0, 3, 5, 6, 7, 8, 17, 0x80, 0xfd} {
		if _, err := ReadState(bytes.NewReader([]byte{b})); !errors.Is(err, ErrProtocol) {
			t.Errorf("byte %#x accepted: %v", b, err)
		}
	}
	if AccessDenied.String() != "ACCESS_DENIED" || State(3).String() != "state(3)" {
		t.Errorf("names %q %q", AccessDenied.String(), State(3).String())
	}
}

// Brief M-09 3.1 point 10: the number and errno are big-endian; a close after the number is
// "errno unknown", a close before it an error.
func TestServerErrorReport(t *testing.T) {
	full := binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(nil, 37), 22)
	r, err := ReadServerError(bytes.NewReader(full))
	if err != nil || r != (ServerErrorReport{Number: 37, Errno: 22, ErrnoKnown: true}) {
		t.Errorf("%+v %v", r, err)
	}
	r, err = ReadServerError(bytes.NewReader(full[:4]))
	if err != nil || r != (ServerErrorReport{Number: 37}) {
		t.Errorf("number only: %+v %v", r, err)
	}
	if _, err := ReadServerError(bytes.NewReader(full[:2])); err == nil {
		t.Errorf("a close before the number accepted")
	}
	if !IsPolicyRefusal(27) || !IsPolicyRefusal(37) || !IsPolicyRefusal(142) || IsPolicyRefusal(160) || IsPolicyRefusal(121) {
		t.Errorf("policy numbers wrong")
	}
}

func TestParamsValidate(t *testing.T) {
	ok := Params{TCP: true, Time: 10, Parallel: 4, Len: 131072, ClientVersion: "x"}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := []func(*Params){
		func(p *Params) { p.UDP = true },
		func(p *Params) { p.TCP = false },
		func(p *Params) { p.Time = 0 },
		func(p *Params) { p.Time = 86401 },
		func(p *Params) { p.Parallel = 129 },
		func(p *Params) { p.Omit = -1 },
		func(p *Params) { p.Reverse, p.Bidirectional = true, true },
		func(p *Params) { p.Len = 1<<20 + 1 },
		func(p *Params) { p.ClientVersion = "" },
	}
	for i, change := range bad {
		p := ok
		change(&p)
		if _, err := p.Encode(); err == nil {
			t.Errorf("case %d accepted: %+v", i, p)
		}
	}
}

// Upstream numbers the streams 1, 3, 4, ... (iperf_add_stream).
func TestStreamIDs(t *testing.T) {
	got := StreamIDs(4)
	if len(got) != 4 || got[0] != 1 || got[1] != 3 || got[2] != 4 || got[3] != 5 {
		t.Errorf("ids %v", got)
	}
}

// T-05, brief M-09 9: a server's result object as upstream 3.16 writes it is read; missing
// members, numbers out of range, fractions where whole numbers belong, and wrong ids are
// refused.
func TestDecodeResults(t *testing.T) {
	const good = `{"cpu_util_total":1.2,"cpu_util_user":0.5,"cpu_util_system":0.7,"sender_has_retransmits":1,` +
		`"congestion_used":"cubic","streams":[{"id":1,"bytes":12500000000,"retransmits":9,"jitter":0,"errors":0,` +
		`"omitted_errors":0,"packets":0,"omitted_packets":0,"start_time":0,"end_time":10.000041}]}`
	r, err := DecodeResults([]byte(good), []int{1})
	if err != nil {
		t.Fatal(err)
	}
	if !r.CPUValid {
		t.Errorf("CPU percentages refused")
	}
	for _, bad := range []string{`"cpu_util_total":101`, `"cpu_util_total":-0.5`} {
		r2, err := DecodeResults([]byte(strings.Replace(good, `"cpu_util_total":1.2`, bad, 1)), []int{1})
		if err != nil || r2.CPUValid {
			t.Errorf("%s: valid %v err %v (out of range is dropped, not an error)", bad, r2.CPUValid, err)
		}
	}
	if r.Streams[0].Bytes != 12_500_000_000 || r.Streams[0].Retransmits != 9 || r.CongestionUsed != "cubic" || !r.Streams[0].HasTimes {
		t.Errorf("%+v", r)
	}
	bad := map[string]string{
		"array":            `[]`,
		"no streams":       strings.Replace(good, `"streams"`, `"x"`, 1),
		"no sender flag":   strings.Replace(good, `"sender_has_retransmits":1,`, ``, 1),
		"negative bytes":   strings.Replace(good, `12500000000`, `-1`, 1),
		"fraction bytes":   strings.Replace(good, `12500000000`, `1.5`, 1),
		"huge bytes":       strings.Replace(good, `12500000000`, `1e300`, 1),
		"wrong id":         strings.Replace(good, `"id":1`, `"id":2`, 1),
		"end before start": strings.Replace(good, `"start_time":0`, `"start_time":11`, 1),
		"half pair":        strings.Replace(good, `"omitted_errors":0,`, ``, 1),
		"trailing":         good + `{}`,
		"flag 2":           strings.Replace(good, `"sender_has_retransmits":1`, `"sender_has_retransmits":2`, 1),
		"long congestion":  strings.Replace(good, `cubic`, `abcdefghijklmnopq`, 1),
	}
	for name, in := range bad {
		if _, err := DecodeResults([]byte(in), []int{1}); !errors.Is(err, ErrProtocol) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := DecodeResults([]byte(good), []int{1, 3}); err == nil {
		t.Errorf("one stream accepted where two were expected")
	}
}

// The client's own results round-trip through the decoder (the server's reading of them).
func TestEncodeResultsRoundTrip(t *testing.T) {
	in := Results{SenderHasRetransmits: -1, Streams: []StreamResult{{ID: 1, Bytes: 42, Retransmits: -1, EndTime: 1, HasTimes: true}, {ID: 3, Bytes: 7, Retransmits: -1, EndTime: 1, HasTimes: true}}}
	b, err := EncodeResults(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := DecodeResults(b, StreamIDs(2))
	if err != nil || out.Streams[0].Bytes != 42 || out.Streams[1].ID != 3 || out.SenderHasRetransmits != -1 {
		t.Errorf("%+v %v (%s)", out, err, b)
	}
}
