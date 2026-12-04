//go:build !router

// Command nmb-components-apply is the root helper of the optional parts (package COMP).
// nmb-components.path starts it when nmbd's request file changes. It takes no argument, reads
// the request as untrusted input and acts only on internal/components' fixed catalog.
package main

import (
	"fmt"
	"os"
	"time"

	"nmb/internal/components"
)

func main() {
	if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "nmb-components-apply: takes no argument")
		os.Exit(2)
	}
	if os.Geteuid() != 0 {
		fmt.Fprintln(os.Stderr, "nmb-components-apply: must run as root")
		os.Exit(1)
	}
	m := components.Machine{Root: "/", UID: 0}
	a := &components.Applier{M: m, Now: time.Now}
	r, done := a.Run(m.ReadWant())
	if !done {
		fmt.Println("nmb-components-apply: nothing to do")
		return
	}
	fmt.Printf("nmb-components-apply: action=%s component=%s outcome=%s %s\n", r.Action, r.ID, r.Outcome, r.Reason)
}
