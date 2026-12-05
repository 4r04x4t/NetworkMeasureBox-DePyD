//go:build !router

package fulld

import (
	"bytes"
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"

	"nmb/internal/speed/ookla"
)

// TERMS: the web page's acceptance is byte for byte the record of --ookla-accept; the state
// follows the records; withdrawing removes both records; a machine without a pin accepts nothing.
func TestOoklaWebAcceptIsTheCLIRecord(t *testing.T) {
	b := newOoklaBed(t)
	if code, _ := b.do(OoklaAccept); code != 0 {
		t.Fatalf("cli accept %d", code)
	}
	st := rtrState{o: StateOpener{Open: b.d.Places.openState, Rule: b.d.Places.fileRule(), Root: b.d.Places.StateRoot}}
	cli, _ := st.Read(ookla.FileAcceptance)
	if err := removeOoklaRecords(st); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(t.TempDir(), "none.sock")
	if s := ooklaTermsState(st, b.d.Pin, sock); s.Accepted || s.Installed || s.Running {
		t.Fatalf("withdrawn but %+v", s)
	}
	if err := ooklaWebAccept(st, b.d.Pin, b.clk.Wall()); err != nil {
		t.Fatal(err)
	}
	web, _ := st.Read(ookla.FileAcceptance)
	if !bytes.Equal(cli, web) || len(web) == 0 {
		t.Fatalf("records differ:\n%s\n%s", cli, web)
	}
	if s := ooklaTermsState(st, b.d.Pin, sock); !s.Accepted || s.Installed || !s.AcceptedAt.Equal(b.clk.Wall()) {
		t.Fatalf("%+v", s)
	}
	other := func() (string, [32]byte, bool) { return "", sha256.Sum256([]byte("another archive")), true }
	if s := ooklaTermsState(st, other, sock); s.Accepted {
		t.Fatal("an acceptance of another archive counts")
	}
	none := func() (string, [32]byte, bool) { return "", [32]byte{}, false }
	if err := ooklaWebAccept(st, none, b.clk.Wall()); err == nil {
		t.Fatal("accepted without a program for this machine")
	}
	if _, err := os.Stat(sock); err == nil {
		t.Fatal("socket")
	}
}
