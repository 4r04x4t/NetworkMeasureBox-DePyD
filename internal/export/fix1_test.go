package export

// Tests of fix round 1 (verifier reports R-02-verify-1), beside the verifiers' own tests in
// verify_behaviour_test.go and verify_security_test.go.

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"unicode/utf8"

	"nmb/internal/speedstore"
)

// keyPager serves one row per page with the keys it is given, then the end.
type keyPager struct {
	keys  []Key
	calls int
}

func (p *keyPager) Next(context.Context, Key, int) ([]speedstore.Row, Key, error) {
	if p.calls >= len(p.keys) {
		return nil, Key{}, nil
	}
	p.calls++
	return []speedstore.Row{{ID: 1, TS: 1}}, p.keys[p.calls-1], nil
}

// REQ-CL-0142, KF-0111 (R02-B4, VS-1): the keys of the newest-first exports go down, by time and
// then by id; a key that stays, goes up or comes back ends the export with ErrPager.
func TestREQCL0142_NewestFirstKeysGoDown(t *testing.T) {
	k := func(ts, id int64) Key { return Key{TS: ts, ID: id, Valid: true} }
	good := [][]Key{{k(9, 1), k(8, 5), k(8, 4), k(-3, 0)}, {k(5, 5)}}
	for _, keys := range good {
		if err := WriteSpeed(context.Background(), io.Discard, &keyPager{keys: keys}, Options{}); err != nil {
			t.Errorf("%v: %v", keys, err)
		}
	}
	bad := [][]Key{{k(9, 1), k(10, 0)}, {k(9, 1), k(9, 2)}, {k(9, 1), k(9, 1)}, {k(9, 1), k(8, 1), k(9, 1)}}
	for _, keys := range bad {
		if err := WriteSpeed(context.Background(), io.Discard, &keyPager{keys: keys}, Options{}); !errors.Is(err, ErrPager) {
			t.Errorf("%v: %v, want ErrPager", keys, err)
		}
	}
}

// REQ-CL-0018 (VS-9): a text cell is cut to maxCellBytes at a whole character; a short text is
// not touched.
func TestREQCL0018_CellIsCutAtAWholeCharacter(t *testing.T) {
	for pad := 0; pad < 4; pad++ {
		s := strings.Repeat("a", maxCellBytes-pad) + strings.Repeat("é€", 4)
		got := string(appendCell(nil, s))
		if len(got) > maxCellBytes || strings.ContainsRune(got, utf8.RuneError) {
			t.Errorf("pad %d: %d bytes, valid %v", pad, len(got), utf8.ValidString(got))
		}
		if !strings.HasPrefix(s, got) || len(got) < maxCellBytes-3 {
			t.Errorf("pad %d: cut to %d bytes, not at the last whole character", pad, len(got))
		}
	}
	short := strings.Repeat("ü", 100)
	if got := string(appendCell(nil, short)); got != short {
		t.Error("a short cell changed")
	}
}

// REQ-CL-0008 (VS-2): servers that come after maxServerItems elements of other things are not
// read; the hosts before them are.
func TestREQCL0008_ServersAllWalkIsBounded(t *testing.T) {
	head := `{"servers":[{"host":"a.example"},` + strings.Repeat("0,", maxServerItems-2)
	for raw, want := range map[string]string{
		head + `{"host":"b.example"}]}`:    "a.example b.example",
		head + `0,{"host":"c.example"}]}`:  "a.example",
		`{"servers":{"host":"a.example"}}`: "",
		`{"servers":[{"host":7}]}`:         "",
		`{"servers":[{"host":"x y"}]}`:     "",
	} {
		if got := serversAll(&speedstore.Row{Engine: "fastcom", RawJSON: &raw}); got != want {
			t.Errorf("%.40q...: %q, want %q", raw, got, want)
		}
	}
}
