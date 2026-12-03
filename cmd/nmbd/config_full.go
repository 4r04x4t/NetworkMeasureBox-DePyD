//go:build !router

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"nmb/internal/fulld"
)

// The settings commands of the full build (package SETTINGS-ALL): --config-list [section],
// --config-get key and --config-set key=value, root only, each alone. entry hands every
// invocation that names one of them here before the other options are read; the router build's
// configEntry is a constant "not mine", so it links none of this. The value of --config-set is
// never repeated in a usage error.

func namesConfig(args []string) bool {
	for _, a := range args {
		name, _, _ := strings.Cut(strings.TrimLeft(a, "-"), "=")
		for _, n := range []string{"config-list", "config-get", "config-set"} {
			if strings.HasPrefix(a, "-") && name == n {
				return true
			}
		}
	}
	return false
}

// parseConfig reads exactly one settings command and its argument.
func parseConfig(args []string) (fulld.ConfigOp, string, error) {
	fs := flag.NewFlagSet("nmbd", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	list := fs.Bool("config-list", false, "")
	get := fs.String("config-get", "", "")
	set := fs.String("config-set", "", "")
	errSet := errors.New("--config-set takes one key=value and no other option (the value is not repeated here)")
	if err := fs.Parse(args); err != nil {
		if *set != "" || strings.Contains(strings.Join(args, " "), "config-set") {
			return 0, "", errSet
		}
		return 0, "", err
	}
	given := 0
	fs.Visit(func(*flag.Flag) { given++ })
	switch {
	case given != 1:
		return 0, "", errors.New("--config-list, --config-get and --config-set take no other option")
	case *list && fs.NArg() <= 1:
		return fulld.ConfigList, fs.Arg(0), nil
	case fs.NArg() > 0 && *set != "":
		return 0, "", errSet
	case fs.NArg() > 0:
		return 0, "", fmt.Errorf("unexpected argument %q", fs.Arg(0))
	case *get != "":
		return fulld.ConfigGet, *get, nil
	case *set != "":
		return fulld.ConfigSet, *set, nil
	}
	return 0, "", errors.New("--config-get and --config-set need a value")
}
