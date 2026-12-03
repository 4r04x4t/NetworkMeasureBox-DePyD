//go:build !router

package login

import (
	"testing"
	"time"
)

// Left (added for the general web server, brief S-01g D2): the time to the session's absolute
// end, not a use of the session.
func TestLeft(t *testing.T) {
	b := newBed(t)
	token := b.session()
	if left, ok := b.l.Left(token); !ok || left != AbsoluteExpiry {
		t.Fatalf("a new session: %v %v", left, ok)
	}
	b.clk.Advance(20 * time.Minute)
	if left, ok := b.l.Left(token); !ok || left != AbsoluteExpiry-20*time.Minute {
		t.Fatalf("after 20 minutes: %v %v", left, ok)
	}
	// Left is no use: 11 minutes later the session is idle for 31 minutes and gone
	b.clk.Advance(11 * time.Minute)
	if _, ok := b.l.Left(token); ok {
		t.Fatal("Left kept an idle session alive")
	}
	for _, bad := range []string{"", "zz", token[:63], token + "0"} {
		if _, ok := b.l.Left(bad); ok {
			t.Fatalf("Left(%q) names a session", bad)
		}
	}
}
