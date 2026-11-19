//go:build !router

package main

import (
	"io"
	"testing"
)

// Without the router tag nothing is changed.
func TestFullProfile(t *testing.T) {
	applyProfile(func(string) string { return "" },
		func(int) int { t.Fatal("GOMAXPROCS set in the full profile"); return 0 },
		func(int64) int64 { t.Fatal("memory limit set in the full profile"); return 0 },
		func(int) int { t.Fatal("GC percent set in the full profile"); return 0 }, io.Discard)
	if profileName != "full" {
		t.Fatal(profileName)
	}
}
