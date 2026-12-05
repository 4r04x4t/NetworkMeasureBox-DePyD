//go:build !router

package cloudflare

import "testing"

func TestColoLocation(t *testing.T) {
	if got := coloLocation("BUD"); got != "Budapest, HU (BUD)" {
		t.Fatal(got)
	}
	if got := coloLocation("QQQ"); got != "Cloudflare QQQ" {
		t.Fatal(got)
	}
}
