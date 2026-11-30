package header

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

func mk(app, ver uint32, ps uint16) []byte {
	b := make([]byte, Size)
	copy(b, Magic)
	binary.BigEndian.PutUint16(b[offPageSize:], ps)
	binary.BigEndian.PutUint32(b[offUserVersion:], ver)
	binary.BigEndian.PutUint32(b[offAppID:], app)
	return b
}

func reason(err error) string {
	var re *RefusedError
	if errors.As(err, &re) {
		return re.Reason
	}
	return ""
}

// T-SNAP-13 (header part; O-F04-235, -221): source guard of 2.7, steps 2, 3 and 5 of 2.8.
func TestCheckNative(t *testing.T) {
	cases := []struct {
		name string
		b    []byte
		want string
	}{
		{"native", mk(AppIDNMB1, 2, 4096), ""},
		{"python", mk(0, 1, 4096), ReasonForeign},
		{"newer", mk(AppIDNMB1, 3, 4096), ReasonNewer},
		{"older", mk(AppIDNMB1, 1, 4096), ReasonOlder},
		{"short", mk(AppIDNMB1, 2, 4096)[:99], ReasonForeign},
		{"bad page size", mk(AppIDNMB1, 2, 1000), ReasonForeign},
		{"not sqlite", append([]byte("SQLite format 4\x00"), make([]byte, 84)...), ReasonForeign},
	}
	for _, c := range cases {
		_, err := CheckNative(c.b)
		if got := reason(err); got != c.want || (c.want == "") != (err == nil) {
			t.Errorf("%s: reason %q err %v, want %q", c.name, got, err, c.want)
		}
	}
}

// Section 4.4: big-endian fields at offsets 60 and 68; page size 1 means 65536.
func TestDecodeByteOrder(t *testing.T) {
	in, err := Decode(mk(0x01020304, 0x0A0B0C0D, 1))
	if err != nil {
		t.Fatal(err)
	}
	if in.AppID != 0x01020304 || in.UserVersion != 0x0A0B0C0D || in.PageSize != 65536 {
		t.Fatalf("decoded %+v", in)
	}
	if string(mk(AppIDNMB1, 2, 4096)[offAppID:offAppID+4]) != "NMB1" {
		t.Fatal("NMB1 is not the bytes N M B 1")
	}
}

func TestRead(t *testing.T) {
	if _, err := Read(bytes.NewReader(make([]byte, 50))); reason(err) != ReasonForeign {
		t.Fatalf("short read: %v", err)
	}
	b, err := Read(bytes.NewReader(mk(AppIDNMB1, 2, 4096)))
	if err != nil || len(b) != Size {
		t.Fatalf("read: %v %d", err, len(b))
	}
}

func FuzzCheckNative(f *testing.F) {
	f.Add(mk(AppIDNMB1, 2, 4096))
	f.Add(mk(0, 0, 1))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		in, err := CheckNative(b)
		if err == nil && (in.AppID != AppIDNMB1 || in.UserVersion < MinKnownVersion ||
			in.UserVersion > MaxKnownVersion || !bytes.HasPrefix(b, []byte(Magic))) {
			t.Fatalf("accepted %+v", in)
		}
		if err != nil && reason(err) == "" {
			t.Fatalf("error without reason: %v", err)
		}
	})
}
