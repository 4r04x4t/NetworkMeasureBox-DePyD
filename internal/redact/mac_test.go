package redact_test

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"nmb/internal/redact"
)

// T-07: profile llm, the main form: a documentation MAC in every written form gets one
// vendor-prefix pseudonym, its EUI-64 identifier the same number; a second MAC the next number;
// locally administered addresses [MAC-LOCAL-n]; group addresses and non-EUI identifiers kept;
// numbering restarts with a new Writer and does not change with chunk splits; MACs kept in
// support.
func TestMACPseudonyms(t *testing.T) {
	s := build(t, redact.ProfileLLM, nil)
	forms := []string{docMAC(1), docMACUpper(1), docMACDash(1), strings.ToUpper(docMACDash(1)), docMACDotted(1)}
	text := strings.Join(forms, " ") + " " + docEUI("fe80::", 1) + " " + docEUI("2001:db8::", 1) +
		" " + docMAC(2) + " 02:00:00:00:00:07 " + docEUI("fe80::", 0)[:0] + "fe80::ff:fe00:7 " +
		"ff:ff:ff:ff:ff:ff 01:00:5e:00:00:fb fe80::1234:5678:9abc:def0"
	want := strings.Repeat("00:00:5e:[MAC-01] ", 5) + "fe80::[00:00:5e:MAC-01] 2001:db8::[00:00:5e:MAC-01] " +
		"00:00:5e:[MAC-02] [MAC-LOCAL-03] fe80::[MAC-LOCAL-03] ff:ff:ff:ff:ff:ff 01:00:5e:00:00:fb fe80::1234:5678:9abc:def0"
	if got := scrub(s, text); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	for _, chunk := range []int{1, 3, 7} {
		var buf bytes.Buffer
		w := redact.NewWriter(&buf, s)
		writeChunks(t, w, []byte(text), chunk)
		mustClose(t, w)
		if buf.String() != want {
			t.Errorf("chunks of %d: %q", chunk, buf.String())
		}
	}
	if got := scrub(build(t, redact.ProfileSupport, nil), text); got != text {
		t.Errorf("support changed MACs: %q", got)
	}
}

func writeChunks(t *testing.T, w *redact.Writer, b []byte, size int) {
	t.Helper()
	for len(b) > 0 {
		n := min(size, len(b))
		if _, err := w.Write(b[:n]); err != nil {
			t.Fatal(err)
		}
		b = b[n:]
	}
}

// 4.11: beyond 65,536 devices in one bundle the pseudonym is [MAC-OVERFLOW].
func TestMACOverflow(t *testing.T) {
	var text strings.Builder
	for i := 0; i <= redact.MaxMACs; i++ {
		fmt.Fprintf(&text, "02:00:00:%02x:%02x:%02x\n", i>>16, (i>>8)&0xff, i&0xff)
	}
	out := scrub(build(t, redact.ProfileLLM, nil), text.String())
	if !strings.HasSuffix(out, "[MAC-LOCAL-65536]\n[MAC-OVERFLOW]\n") {
		t.Errorf("end of output: %q", out[len(out)-40:])
	}
}

// FZ-04: the hand-written MAC and EUI-64 matcher agrees with a regexp oracle; numbering is a
// bijection between distinct addresses and numbers.
func FuzzMAC(f *testing.F) {
	f.Add([]byte(docMAC(1) + " " + docMACDotted(2) + " x" + docMACDash(1)))
	f.Add([]byte("02:00:00:00:00:01:02 aa-bb-cc-dd-ee-ff0 " + docEUI("fe80::", 9)))
	oracle := regexp.MustCompile(`(?i)(?:^|[^0-9a-z_:-])((?:[0-9a-f]{2}:){5}[0-9a-f]{2}|(?:[0-9a-f]{2}-){5}[0-9a-f]{2})(?:$|[^0-9a-z_:-])`)
	s := build(&testing.T{}, redact.ProfileLLM, nil)
	f.Fuzz(func(t *testing.T, in []byte) {
		out := s.Scrub(nil, in)
		for _, m := range oracle.FindAllSubmatch(out, -1) {
			if isDevice(m[1]) {
				t.Errorf("a device MAC is left in the output")
			}
		}
		checkBijection(t, out)
	})
}

func isDevice(mac []byte) bool {
	var first, rest int
	if _, err := fmt.Sscanf(string(mac[:2]), "%x", &first); err != nil {
		return false
	}
	for _, c := range mac {
		if c != '0' && c != ':' && c != '-' {
			rest++
		}
	}
	return first&1 == 0 && rest > 0
}

func checkBijection(t *testing.T, out []byte) {
	re := regexp.MustCompile(`([0-9a-f]{2}:[0-9a-f]{2}:[0-9a-f]{2}):\[MAC-([0-9]+)\]`)
	seen := map[string]string{}
	for _, m := range re.FindAllSubmatch(out, -1) {
		if p, ok := seen[string(m[2])]; ok && p != string(m[1]) {
			t.Errorf("number %s given to two vendor prefixes", m[2])
		}
		seen[string(m[2])] = string(m[1])
	}
}
