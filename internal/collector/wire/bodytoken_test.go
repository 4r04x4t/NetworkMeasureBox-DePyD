package wire

import (
	"strings"
	"testing"
)

func TestBodyTokenRoundTrip(t *testing.T) {
	b := AppendBodyToken(nil, "nmbc_abc", []byte(`{"a":1}`))
	r := strings.NewReader(string(b))
	tok, used, ok := ReadBodyToken(r, 200)
	rest := make([]byte, r.Len())
	_, _ = r.Read(rest)
	if !ok || tok != "nmbc_abc" || used != int64(len("token=nmbc_abc\n")) || string(rest) != `{"a":1}` {
		t.Fatalf("got %q %d %v rest %q", tok, used, ok, rest)
	}
}

// TestBodyTokenRefused: no prefix, no newline within the cap, empty value, short body; the
// reader never goes past the cap.
func TestBodyTokenRefused(t *testing.T) {
	for _, in := range []string{
		`{"box_uid": "x"}`,
		"token=" + strings.Repeat("a", 11) + "\n{}",
		"token=\n{}",
		"token=abc",
		"Token=abc\n{}",
		"",
	} {
		r := strings.NewReader(in)
		if _, used, ok := ReadBodyToken(r, 10); ok || used > int64(len("token=")+10+1) {
			t.Errorf("%q: ok=%v used=%d", in, ok, used)
		}
	}
}
