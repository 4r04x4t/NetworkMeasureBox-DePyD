//go:build router

package runner

import "nmb/internal/ipc"

// Verbs serves the runner's verbs for callers (the root component only).
func (r *Runner) Verbs(callers ipc.Callers) []ipc.Verb {
	specs := Specs(callers)
	return []ipc.Verb{
		{Spec: specs[0], Handle: r.handleRun},
		{Spec: specs[1], Handle: r.handleJob},
		{Spec: specs[2], Handle: r.handleStop},
	}
}
