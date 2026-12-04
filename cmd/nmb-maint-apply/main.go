//go:build !router

// Command nmb-maint-apply is the root helper of the box's maintenance (package G6).
// nmb-maint.path starts it when nmbd's request file changes. It takes no argument, reads nmbd's
// request as untrusted input (internal/maint), acts only on allow-listed units and kernel keys,
// runs the audit and publishes the status.
package main

import (
	"fmt"
	"os"

	"nmb/internal/maint"
)

func main() {
	if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "nmb-maint-apply: takes no argument")
		os.Exit(2)
	}
	if os.Geteuid() != 0 {
		fmt.Fprintln(os.Stderr, "nmb-maint-apply: must run as root")
		os.Exit(1)
	}
	a := &maint.Applier{Sys: maint.Machine{}, Store: maint.FileStore{Dir: maint.StateDir}}
	st := a.Run(maint.ReadWant())
	fmt.Printf("nmb-maint-apply: action=%s result=%s %s\n", st.LastAction, st.LastResult, st.Reason)
}
