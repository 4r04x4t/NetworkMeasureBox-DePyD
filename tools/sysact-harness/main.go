//go:build !router

// Command sysact-harness runs the read-only actions of the G1 root helper (tasks, journal,
// package check) on the real machine and prints a summary; tools/sysact-harness.sh runs it under
// nmb-sysact.service's own sandbox. It never reboots, restarts or writes a file.
package main

import (
	"fmt"
	"os"

	"nmb/internal/sysact"
)

func main() {
	m := sysact.Machine{}
	rc := 0
	t, err := m.Tasks()
	fmt.Printf("tasks: %d err=%v\n", len(t), err)
	if err != nil || len(t) < 2 {
		rc = 1
	}
	for _, u := range []string{sysact.JournalSystem, "nmbd.service"} {
		l, err := m.Journal(u, 20)
		fmt.Printf("journal %s: %d lines err=%v\n", u, len(l), err)
		if err != nil {
			rc = 1
		}
	}
	u, err := m.Updates()
	n := -1
	if u.Count != nil {
		n = *u.Count
	}
	fmt.Printf("updates: manager=%s count=%d version=%q cached=%q staged=%v err=%v\n", u.Manager, n, u.Version, u.Cached, u.Staged != nil && *u.Staged, err)
	if err != nil {
		rc = 1
	}
	if _, err := m.Journal("sshd.service", 20); err == nil {
		fmt.Println("journal of a unit off the list was read")
		rc = 1
	}
	os.Exit(rc)
}
