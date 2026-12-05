//go:build !router

package nmbcli

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// action is one row of run's table: Python's catalog actions that the native build has, each
// the same client body as its own command (no second implementation).
type action struct {
	id      string
	value   bool // takes one KEY=VALUE
	confirm bool // needs --yes
	do      func(d Deps, c call) int
}

func actions() []action {
	return []action{
		{id: "speed.run", do: func(d Deps, _ call) int { return d.Socket.Speed(false, d.Stdout, d.Stderr) }},
		{id: "speed.cancel", do: func(d Deps, _ call) int { return d.Socket.Speed(true, d.Stdout, d.Stderr) }},
		{id: "update.check", do: func(d Deps, _ call) int { return d.Socket.Update(false, d.Stdout, d.Stderr) }},
		{id: "update.apply", confirm: true, do: func(d Deps, _ call) int { return d.Socket.Update(true, d.Stdout, d.Stderr) }},
		{id: "config.set", value: true,
			do: func(d Deps, c call) int { return d.Socket.Config(ConfigSet, c.args[1], d.Stdout, d.Stderr) }},
	}
}

func actionIDs() []string {
	var ids []string
	for _, a := range actions() {
		ids = append(ids, a.id)
	}
	return ids
}

func findAction(id string) (action, bool) {
	i := slices.IndexFunc(actions(), func(a action) bool { return a.id == id })
	if i < 0 {
		return action{}, false
	}
	return actions()[i], true
}

// checkRun: a known action, its value when it takes one, and --yes where it asks.
func checkRun(c call) error {
	a, ok := findAction(c.arg)
	switch {
	case !ok:
		return fmt.Errorf("run: unknown action %q (one of: %s)", c.arg, strings.Join(actionIDs(), ", "))
	case a.value != (len(c.args) == 2):
		return fmt.Errorf("run: %s takes %s", a.id, map[bool]string{true: "one KEY=VALUE", false: "no value"}[a.value])
	case a.value && !strings.Contains(c.args[1], "="):
		return errors.New("run: the value is KEY=VALUE")
	case a.confirm && !c.opt.yes:
		return fmt.Errorf("run: %s needs --yes", a.id)
	}
	return nil
}

// runAction runs a checked action (root).
func runAction(d Deps, c call) int {
	a, _ := findAction(c.arg)
	return a.do(d, c)
}
