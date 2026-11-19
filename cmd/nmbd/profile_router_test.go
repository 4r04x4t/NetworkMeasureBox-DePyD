//go:build router

package main

import "testing"

// RT-1043a / brief 5.2: the router build sets GOMAXPROCS=1 and a 5 MiB memory limit, but never
// over a value the environment chose.
func TestRouterProfile(t *testing.T) {
	cases := []struct {
		env              map[string]string
		wantProcs, wantL int64
	}{
		{map[string]string{}, 1, 5 << 20},
		{map[string]string{"GOMAXPROCS": "2"}, -1, 5 << 20},
		{map[string]string{"GOMEMLIMIT": "8MiB"}, 1, -1},
	}
	for _, c := range cases {
		procs, limit := int64(-1), int64(-1)
		applyProfile(func(k string) string { return c.env[k] },
			func(n int) int { procs = int64(n); return 0 },
			func(n int64) int64 { limit = n; return 0 })
		if procs != c.wantProcs || limit != c.wantL || profileName != "router" {
			t.Errorf("env %v: procs %d limit %d profile %s", c.env, procs, limit, profileName)
		}
	}
}
