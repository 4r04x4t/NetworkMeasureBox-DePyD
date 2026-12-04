//go:build router

package runner

// verbNames are the verbs Verbs serves on the router.
var verbNames = []string{VerbRun, VerbJob, VerbStop}

// restartAge: the router counts from the newest run only after a fresh boot (SCHEDFIX tests).
const restartAge = false
