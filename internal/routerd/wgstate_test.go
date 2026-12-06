package routerd

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseWGState(t *testing.T) {
	got := parseWGState([]byte("state=on port=51820 peers=2 recent=1\n"))
	want := []wgMember{{"wg_state", "on"}, {"wg_peers", int64(2)}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestParseWGStateRefusesOddValues(t *testing.T) {
	for _, in := range []string{"", "state=up peers=1", "state=<b>", "peers=2", "state=On", "state=on\x00"} {
		if got := parseWGState([]byte(in)); len(got) != 0 {
			t.Errorf("%q: got %v, want nothing", in, got)
		}
	}
	for _, in := range []string{"state=off peers=-1", "state=off peers=1000", "state=off peers=x", "state=off peers="} {
		if got := parseWGState([]byte(in)); !reflect.DeepEqual(got, []wgMember{{"wg_state", "off"}}) {
			t.Errorf("%q: got %v, want the state alone", in, got)
		}
	}
}

func TestReadWGStateBounds(t *testing.T) {
	dir := t.TempDir()
	if got := readWGState(filepath.Join(dir, "none")); got != nil {
		t.Fatalf("missing file: %v", got)
	}
	big := filepath.Join(dir, "big")
	if err := os.WriteFile(big, []byte("state=on "+strings.Repeat("x", wgStateMax)), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readWGState(big); got != nil {
		t.Fatalf("oversized file: %v", got)
	}
	ok := filepath.Join(dir, "ok")
	if err := os.WriteFile(ok, []byte("state=broken port=51820 peers=0 recent=0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readWGState(ok); !reflect.DeepEqual(got, []wgMember{{"wg_state", "broken"}, {"wg_peers", int64(0)}}) {
		t.Fatalf("got %v", got)
	}
}
