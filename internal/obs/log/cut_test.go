package log

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

type cutExpect struct {
	LineBytes int               `json:"line_bytes"`
	SHA256    string            `json:"sha256"`
	Cut       int               `json:"cut"`
	Ends      map[string]string `json:"ends,omitempty"`
}

var markerRE = regexp.MustCompile(`…\[cut ([0-9]+) bytes\]$`)

// cutInvariants checks the rules of brief 3.1.9 on a produced line and returns what it found.
func cutInvariants(t *testing.T, line []byte) cutExpect {
	t.Helper()
	if len(line) > LineMax || !bytes.HasSuffix(line, []byte("}\n")) {
		t.Fatalf("line of %d bytes, limit %d", len(line), LineMax)
	}
	ms, err := topMembers(line[:len(line)-1])
	if err != nil {
		t.Fatalf("not a line: %v", err)
	}
	got := cutExpect{LineBytes: len(line), Ends: map[string]string{}}
	sum := sha256.Sum256(line)
	got.SHA256 = hex.EncodeToString(sum[:])
	markers := 0
	limits := map[string]int{"msg": MsgMax, "err": ErrMax, "stack": StackMax, "values": ValuesMax}
	for _, m := range ms {
		if lim, ok := limits[m.key]; ok && len(m.raw)-2 > lim {
			t.Errorf("%s is %d bytes, limit %d", m.key, len(m.raw)-2, lim)
		}
		if m.key == "cut" {
			got.Cut, _ = strconv.Atoi(string(m.raw))
		}
		if m.key == "msg" || m.key == "err" || m.key == "stack" {
			text := strings.TrimSuffix(strings.TrimPrefix(string(m.raw), `"`), `"`)
			if sm := markerRE.FindStringSubmatch(text); sm != nil {
				n, _ := strconv.Atoi(sm[1])
				markers += n
				got.Ends[m.key] = sm[0]
			}
		}
	}
	if got.Cut < markers {
		t.Errorf("cut %d is below the field markers' total %d", got.Cut, markers)
	}
	return got
}

// T-C03-68 (O-F04-297, O-F04-322): the length rules at each limit for every field type, encoded
// bytes counted with escapes, markers and cut together.
func TestCutVectors(t *testing.T) {
	for _, v := range loadVectors(t, "cut.json", "line") {
		t.Run(v.ID, func(t *testing.T) {
			var in lineInput
			if err := json.Unmarshal(v.Input, &in); err != nil {
				t.Fatal(err)
			}
			got := cutInvariants(t, encodeInput(t, in))
			var want cutExpect
			if err := json.Unmarshal(v.Expect, &want); err != nil {
				t.Fatal(err)
			}
			if got.SHA256 != want.SHA256 || got.Cut != want.Cut || got.LineBytes != want.LineBytes ||
				len(got.Ends) != len(want.Ends) {
				t.Errorf("%s\n got %+v\nwant %+v", v.Desc, got, want)
			}
		})
	}
}

// The hand-computed case of brief 3.1.9: 1,100 bytes of msg keep 1,007 and the marker of 93.
func TestCutByHand(t *testing.T) {
	enc, n := cutText(bytes.Repeat([]byte("a"), 1100), MsgMax)
	want := strings.Repeat("a", 1007) + "…[cut 93 bytes]"
	if string(enc) != want || n != 93 || len(enc) != MsgMax {
		t.Fatalf("got %d bytes n=%d", len(enc), n)
	}
	enc, n = cutText(bytes.Repeat([]byte(`\"`), 600), MsgMax)
	if len(enc) > MsgMax || n%2 != 0 || bytes.HasSuffix(bytes.TrimSuffix(enc, cutMarker(n)), []byte(`\`)) {
		t.Fatalf("an escape was split: %d bytes n=%d", len(enc), n)
	}
}
