//go:build !router

package main

import "testing"

func TestParseMode(t *testing.T) {
	good := [][]string{{"--mode", "router", "--lan", "eth0", "--wan", "eth1"}, {"--mode=standalone"}, {"--mode-confirm", "x1"},
		{"--mode", "router", "--lan", "a", "--wan", "b", "--dmz", "c"}}
	for _, g := range good {
		if !namesMode(g) {
			t.Errorf("%v not named", g)
		}
		if _, err := parseMode(g); err != nil {
			t.Errorf("%v: %v", g, err)
		}
	}
	bad := [][]string{{"--mode", "router"}, {"--mode", "standalone", "--lan", "x"}, {"--mode", "x"}, {"--mode-confirm", "a", "--lan", "b"},
		{"--mode", "router", "--lan", "a", "--wan", "b", "extra"}, {"--mode", "router", "--mode-confirm", "a"}, {"--mode", "standalone", "--status"}}
	for _, b := range bad {
		if _, err := parseMode(b); err == nil {
			t.Errorf("%v accepted", b)
		}
	}
	if namesMode([]string{"--status"}) {
		t.Error("--status taken as a mode command")
	}
}
