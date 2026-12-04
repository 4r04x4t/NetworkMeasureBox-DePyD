//go:build !router

// Command nmb-botact-apply is the root helper of the Telegram bot's page (package BOT-WEB).
// nmb-botact.path starts it when nmbd's request file changes. It takes no argument, reads nmbd's
// request and token file as untrusted input and does only what internal/botact names.
package main

import (
	"fmt"
	"os"
	"time"

	"nmb/internal/botact"
)

func main() {
	if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "nmb-botact-apply: takes no argument")
		os.Exit(2)
	}
	if os.Geteuid() != 0 {
		fmt.Fprintln(os.Stderr, "nmb-botact-apply: must run as root")
		os.Exit(1)
	}
	a := &botact.Applier{Sys: botact.Machine{}, Store: botact.FileStore{Dir: botact.StateDir},
		Now: func() int64 { return time.Now().Unix() }, Sleep: time.Sleep}
	r, done := a.Run(botact.ReadWant())
	if !done {
		fmt.Println("nmb-botact-apply: nothing to do")
		return
	}
	fmt.Printf("nmb-botact-apply: action=%s outcome=%s %s\n", r.Action, r.Outcome, r.Reason)
}
