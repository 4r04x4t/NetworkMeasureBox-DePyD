//go:build !router

// Command nmb-remote-apply is the root helper of the owner's remote shell switch (brief P-16).
// nmb-remote.path starts it when nmbd's request file changes, and nmb-remote-revert.timer every
// 30 s for the confirm window and the status. It takes no argument and reads nmbd's request as
// untrusted input (internal/remote).
package main

import (
	"fmt"
	"os"
	"time"

	"nmb/internal/remote"
)

func main() {
	if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "nmb-remote-apply: takes no argument")
		os.Exit(2)
	}
	if os.Geteuid() != 0 {
		fmt.Fprintln(os.Stderr, "nmb-remote-apply: must run as root")
		os.Exit(1)
	}
	a := &remote.Applier{Sys: remote.NewMachine(), Store: remote.FileStore{Dir: remote.StateDir},
		Now: func() int64 { return time.Now().Unix() }}
	st := a.Run(remote.ReadWant())
	fmt.Printf("nmb-remote-apply: running=%v keys_only=%v result=%s %s\n", st.Running, st.KeysOnly, st.LastResult, st.Reason)
}
