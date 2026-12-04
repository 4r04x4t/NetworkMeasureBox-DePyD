//go:build !router

package fulld

import (
	"net/netip"
	"testing"

	"nmb/internal/web/api/portfwd"
)

// The page's list round-trips through the state file; none is an empty list.
func TestPortfwdStore(t *testing.T) {
	s := portfwdStore{storedPlaces(t)}
	if got, err := s.Load(); err != nil || len(got) != 0 {
		t.Fatalf("empty: %v %v", got, err)
	}
	want := []portfwd.Rule{{Proto: "tcp", Port: 8443, To: netip.MustParseAddr("192.0.2.10"), ToPort: 443}}
	if err := s.Save(want); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Load(); err != nil || len(got) != 1 || got[0] != want[0] {
		t.Fatalf("kept: %v %v", got, err)
	}
}
