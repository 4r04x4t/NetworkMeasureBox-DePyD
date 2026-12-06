package routerd

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseGeoState(t *testing.T) {
	in := "mode=auto\ngeo=HU\nkernel=US\neffective=HU\nchecked=1765000000\n"
	want := []kvString{{"wifi_country_mode", "auto"}, {"geo_country", "HU"}, {"reg_kernel", "US"}, {"reg_effective", "HU"}}
	if got := parseGeoState([]byte(in)); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestParseGeoStateRefusesOddValues(t *testing.T) {
	for _, in := range []string{"geo=hu", "geo=HUN", "geo=<b>", "mode=manual", "kernel=", "effective=H\x00", "x=HU"} {
		if got := parseGeoState([]byte(in)); len(got) != 0 {
			t.Errorf("%q: got %v, want nothing", in, got)
		}
	}
}

func TestReadGeoStateBounds(t *testing.T) {
	dir := t.TempDir()
	if got := readGeoState(filepath.Join(dir, "none")); got != nil {
		t.Fatalf("missing file: %v", got)
	}
	big := filepath.Join(dir, "big")
	if err := os.WriteFile(big, []byte("geo=HU\n"+strings.Repeat("x", geoStateMax)), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readGeoState(big); got != nil {
		t.Fatalf("oversized file: %v", got)
	}
	ok := filepath.Join(dir, "ok")
	if err := os.WriteFile(ok, []byte("geo=DE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readGeoState(ok); len(got) != 1 || got[0].value != "DE" {
		t.Fatalf("got %v", got)
	}
}
