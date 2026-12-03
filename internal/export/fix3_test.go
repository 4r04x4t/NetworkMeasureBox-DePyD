package export

// Test of fix round 3 (verifier reports R-02-verify-1, finding VS-T b): the "key not valid"
// rule must fail at once, not only through go test's timeout.

import (
	"context"
	"errors"
	"io"
	"testing"
)

// REQ-CL-0142, KF-0111 (VS-T b, R02-B2): a page whose key is not valid ends the export with
// ErrPager, on the first page and on a later one. keyPager stops after its keys, so without the
// rule the export would end without an error instead of hanging.
func TestREQCL0142_InvalidKeyEndsAtOnce(t *testing.T) {
	k := func(ts, id int64) Key { return Key{TS: ts, ID: id, Valid: true} }
	for _, keys := range [][]Key{{{}}, {k(9, 1), {}}, {k(9, 1), {TS: 5, ID: 1}}} {
		p := &keyPager{keys: keys}
		if err := WriteSpeed(context.Background(), io.Discard, p, Options{}); !errors.Is(err, ErrPager) {
			t.Errorf("%v: %v, want ErrPager", keys, err)
		}
		if p.calls != len(keys) {
			t.Errorf("%v: %d reads, want %d", keys, p.calls, len(keys))
		}
	}
}
