// Package exec is analysis test data: F-04's command runner, the one product place that may
// import os/exec (F-04d 4.0.6, T-IF-1; O-F04-386, O-F04-452). No finding.
package exec

import "os/exec"

// Command builds the command of a tool found at an absolute path.
func Command(path string) *exec.Cmd { return exec.Command(path) }
