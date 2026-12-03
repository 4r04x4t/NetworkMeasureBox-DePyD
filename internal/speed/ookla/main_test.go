//go:build !router

package ookla

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nmb/internal/testbed/host"
)

// TestMain doubles as the fake Ookla program: a copy of this test binary named "speedtest"
// plays the scenario in $HOME/scenario.json and records its argv and environment in $HOME.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "speedtest" {
		os.Exit(fakeProgram())
	}
	host.Main(m)
}

type scenario struct {
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
	Exit   int    `json:"exit"`
	Sleep  int    `json:"sleep_ms"`
	Spew   int    `json:"spew"` // bytes of stdout beyond any limit
}

func fakeProgram() int {
	home := os.Getenv("HOME")
	_ = os.WriteFile(filepath.Join(home, "argv.txt"), []byte(strings.Join(os.Args[1:], "\n")), 0o600)
	_ = os.WriteFile(filepath.Join(home, "env.txt"), []byte(strings.Join(os.Environ(), "\n")), 0o600)
	b, err := os.ReadFile(filepath.Join(home, "scenario.json"))
	if err != nil {
		return 99
	}
	var s scenario
	if json.Unmarshal(b, &s) != nil {
		return 98
	}
	if s.Sleep > 0 {
		time.Sleep(time.Duration(s.Sleep) * time.Millisecond)
	}
	_, _ = os.Stdout.WriteString(s.Stdout)
	_, _ = os.Stderr.WriteString(s.Stderr)
	if s.Spew > 0 {
		_, _ = os.Stdout.Write(make([]byte, s.Spew))
	}
	return s.Exit
}
