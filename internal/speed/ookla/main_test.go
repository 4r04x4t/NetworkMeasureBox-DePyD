//go:build !router

package ookla

import (
	"encoding/json"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"nmb/internal/testbed/host"
)

// TestMain doubles as the fake Ookla program: a copy of this test binary named "speedtest"
// plays the scenario in its working folder (the engine runs it in the home) and records its
// argv there.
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
	Hang   bool   `json:"hang"` // ignore SIGTERM and wait to be killed
	Spew   int    `json:"spew"` // bytes of stdout beyond any limit
}

func fakeProgram() int {
	home, err := os.Getwd()
	if err != nil {
		return 97
	}
	_ = os.WriteFile(filepath.Join(home, "argv.txt"), []byte(strings.Join(os.Args[1:], "\n")), 0o600) // #nosec G703 -- the test's own folder
	b, err := os.ReadFile(filepath.Join(home, "scenario.json"))                                       // #nosec G304,G703 -- the test's own file
	if err != nil {
		return 99
	}
	var s scenario
	if json.Unmarshal(b, &s) != nil {
		return 98
	}
	if s.Hang {
		signal.Ignore(syscall.SIGTERM)
		c := make(chan os.Signal, 1)
		signal.Notify(c, syscall.SIGUSR1)
		<-c // only SIGKILL ends it
	}
	_, _ = os.Stdout.WriteString(s.Stdout)
	_, _ = os.Stderr.WriteString(s.Stderr)
	if s.Spew > 0 {
		_, _ = os.Stdout.Write(make([]byte, s.Spew))
	}
	return s.Exit
}
