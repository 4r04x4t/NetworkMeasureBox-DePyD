//go:build !router

// Command nmb-sysact-apply is the root helper of the owner's system actions (package G1).
// nmb-sysact.path starts it when nmbd's request file changes. It takes no argument, reads nmbd's
// request as untrusted input and does only what internal/sysact's allow lists name.
package main

import (
	"fmt"
	"nmb/internal/clock"
	"os"

	"nmb/internal/sysact"
)

func main() {
	if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "nmb-sysact-apply: takes no argument")
		os.Exit(2)
	}
	if os.Geteuid() != 0 {
		fmt.Fprintln(os.Stderr, "nmb-sysact-apply: must run as root")
		os.Exit(1)
	}
	clk := clock.New(nil, nil)
	a := &sysact.Applier{Sys: sysact.Machine{Clock: clk}, Store: sysact.FileStore{Dir: sysact.StateDir},
		Now: func() int64 { return clk.Wall().Unix() }}
	r, done := a.Run(sysact.ReadWant())
	if !done {
		fmt.Println("nmb-sysact-apply: nothing to do")
		return
	}
	fmt.Printf("nmb-sysact-apply: action=%s unit=%s outcome=%s %s\n", r.Action, r.Unit, r.Outcome, r.Reason)
}
