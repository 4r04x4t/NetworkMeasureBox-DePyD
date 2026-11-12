// Package host is analysis test data: the test bed re-executes the test binary (5.8 allowed
// places; T-IF-1 is scoped to product files, O-F04-452). No finding.
package host

import "os/exec"

// reExec builds the child of a re-executed test binary.
func reExec(self string) *exec.Cmd { return exec.Command(self, "-test.run=^$") }
