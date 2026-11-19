//go:build router

package main

import (
	"strings"
	"testing"
)

// RT-1043a / brief 5.2: the router build sets GOMAXPROCS=1 and a 5 MiB memory limit, but never
// over a valid value the environment chose. RT-1043a2: an invalid value does not drop the router
// limit; the router value is applied and a warning names the variable. RT-1043a3 A3-R23: GC
// percent 50 unless GOGC is valid, set in the binary (the init script sets no Go variable).
func TestRouterProfile(t *testing.T) {
	cases := []struct {
		env              map[string]string
		wantProcs, wantL int64
		wantGC           int64
		wantWarn         string
	}{
		{map[string]string{}, 1, 5 << 20, 50, ""},
		{map[string]string{"GOMAXPROCS": "2"}, -1, 5 << 20, 50, ""},
		{map[string]string{"GOMEMLIMIT": "8MiB"}, 1, -1, 50, ""},
		{map[string]string{"GOMEMLIMIT": "off"}, 1, -1, 50, ""},
		{map[string]string{"GOMAXPROCS": "abc"}, 1, 5 << 20, 50, "GOMAXPROCS"},
		{map[string]string{"GOMAXPROCS": "0"}, 1, 5 << 20, 50, "GOMAXPROCS"},
		{map[string]string{"GOMAXPROCS": "-3"}, 1, 5 << 20, 50, "GOMAXPROCS"},
		{map[string]string{"GOMEMLIMIT": "5 MiB"}, 1, 5 << 20, 50, "GOMEMLIMIT"},
		{map[string]string{"GOMEMLIMIT": "lots"}, 1, 5 << 20, 50, "GOMEMLIMIT"},
		{map[string]string{"GOMEMLIMIT": "-1MiB"}, 1, 5 << 20, 50, "GOMEMLIMIT"},
		{map[string]string{"GOGC": "100"}, 1, 5 << 20, -1, ""},
		{map[string]string{"GOGC": "off"}, 1, 5 << 20, -1, ""},
		{map[string]string{"GOGC": "fast"}, 1, 5 << 20, 50, "GOGC"},
	}
	for _, c := range cases {
		procs, limit, gc := int64(-1), int64(-1), int64(-1)
		var warn strings.Builder
		applyProfile(func(k string) string { return c.env[k] },
			func(n int) int { procs = int64(n); return 0 },
			func(n int64) int64 { limit = n; return 0 },
			func(n int) int { gc = int64(n); return 0 }, &warn)
		if procs != c.wantProcs || limit != c.wantL || gc != c.wantGC || profileName != "router" {
			t.Errorf("env %v: procs %d limit %d gc %d profile %s", c.env, procs, limit, gc, profileName)
		}
		got := warn.String()
		if (c.wantWarn == "") != (got == "") || !strings.Contains(got, c.wantWarn) {
			t.Errorf("env %v: warning %q, want one naming %q", c.env, got, c.wantWarn)
		}
	}
}
