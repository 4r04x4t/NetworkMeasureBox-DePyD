//go:build !router

// Command nmb-components-apply is the root helper of the optional parts (package COMP).
// nmb-components.path starts it with no argument when nmbd's request file changes; it reads the
// request as untrusted input and acts only on internal/components' fixed catalog.
//
// The installer (packaging/install/install.sh) calls it as "nmb-components-apply ACTION ID": the
// two words become the same request the web page writes and go through the same parse, record,
// audit line and published report, so the installer and the page cannot disagree.
package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"nmb/internal/clock"
	"os"
	"time"

	"nmb/internal/components"
)

// Exit codes of a request given on the command line.
const (
	exitOK      = 0
	exitFailed  = 1
	exitUsage   = 2
	exitRefused = 3
	ridBytes    = 8 // 16 hex digits, the request id form ParseWant takes
)

func main() {
	if len(os.Args) != 1 && len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "nmb-components-apply: takes no argument, or ACTION COMPONENT")
		os.Exit(exitUsage)
	}
	if os.Geteuid() != 0 {
		fmt.Fprintln(os.Stderr, "nmb-components-apply: must run as root")
		os.Exit(exitFailed)
	}
	clk := clock.New(nil, nil)
	m := components.Machine{Root: "/", UID: 0, Clock: clk}
	a := &components.Applier{M: m, Now: clk.Wall}
	given := len(os.Args) == 3
	req := m.ReadWant()
	if given {
		b, err := argWant(os.Args[1], os.Args[2], clk.Wall())
		if err != nil {
			fmt.Fprintln(os.Stderr, "nmb-components-apply:", err)
			os.Exit(exitUsage)
		}
		req = b
	}
	r, done := a.Run(req)
	if !done {
		fmt.Println("nmb-components-apply: nothing to do")
		if given {
			os.Exit(exitFailed) // a fresh request not handled: its record could not be written
		}
		return
	}
	fmt.Printf("nmb-components-apply: action=%s component=%s outcome=%s %s\n", r.Action, r.ID, r.Outcome, r.Reason)
	os.Exit(outcomeExit(r.Outcome))
}

// argWant turns the two command line words into the page's request form; ParseWant (inside Run)
// decides again whether it is allowed.
func argWant(action, id string, now time.Time) ([]byte, error) {
	rid := make([]byte, ridBytes)
	if _, err := rand.Read(rid); err != nil {
		return nil, fmt.Errorf("request id: %w", err)
	}
	b, err := json.Marshal(components.Want{Action: action, ID: id, RID: hex.EncodeToString(rid), At: now.Unix()})
	if err != nil {
		return nil, fmt.Errorf("request: %w", err)
	}
	if _, err := components.ParseWant(b); err != nil {
		return nil, fmt.Errorf("%q %q is not an action on a catalog component", action, id)
	}
	return b, nil
}

func outcomeExit(o string) int {
	switch o {
	case components.OutOK:
		return exitOK
	case components.OutRefused:
		return exitRefused
	}
	return exitFailed
}
