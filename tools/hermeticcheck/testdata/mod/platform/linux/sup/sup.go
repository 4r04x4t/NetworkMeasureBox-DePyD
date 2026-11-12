// Package sup is analysis test data: the Supervisor starts children only through the runner's
// Start (F-04d 4.0.6), so its own os/exec import is refused.
package sup

import "os/exec" // want:exec

// start would start a child itself.
func start(path string) error { return exec.Command(path).Start() }
