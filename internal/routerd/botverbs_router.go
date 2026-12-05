//go:build router

package routerd

import "nmb/internal/ipc"

// openToBot is the router's: the bot calls status.get only (package RT-BOT-1, brief D4), so
// no verb is opened to it.
func openToBot(verbs []ipc.Verb) []ipc.Verb { return verbs }

func (*daemon) historyVerbs() []ipc.Verb { return nil }

func (*daemon) historyOutages(ow *outageWatch) ipc.Handler { return ow.serve }

// termsVerbs: the router build has no terms CLI.
func (*daemon) termsVerbs() []ipc.Verb { return nil }
