//go:build !router

package main

import (
	"errors"
	"flag"
	"io"
	"strings"

	"nmb/internal/fulld"
)

// The mode commands of the full build (package N-03 part 3): --mode MODE [--lan IF --wan IF
// [--dmz IF]] and --mode-confirm ID, root only. configEntry hands an invocation that names one
// of them here; the router build links none of it.

func namesMode(args []string) bool {
	for _, a := range args {
		name, _, _ := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if strings.HasPrefix(a, "-") && (name == "mode" || name == "mode-confirm") {
			return true
		}
	}
	return false
}

// parseMode reads exactly one mode command; the values are checked again by nmb-netd.
func parseMode(args []string) (fulld.ModeArgs, error) {
	fs := flag.NewFlagSet("nmbd", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var a fulld.ModeArgs
	fs.StringVar(&a.Mode, "mode", "", "")
	fs.StringVar(&a.Confirm, "mode-confirm", "", "")
	fs.StringVar(&a.LAN, "lan", "", "")
	fs.StringVar(&a.WAN, "wan", "", "")
	fs.StringVar(&a.DMZ, "dmz", "", "")
	if err := fs.Parse(args); err != nil {
		return a, err
	}
	if fs.NArg() > 0 {
		return a, errors.New("unexpected argument")
	}
	return a, checkMode(a)
}

// checkMode: one of the two commands, links only with router mode, router mode with both.
func checkMode(a fulld.ModeArgs) error {
	links := a.LAN != "" || a.WAN != "" || a.DMZ != ""
	switch {
	case (a.Mode == "") == (a.Confirm == ""):
		return errors.New("give --mode or --mode-confirm")
	case a.Confirm != "" && links:
		return errors.New("--mode-confirm takes no other option")
	case a.Mode == "router" && (a.LAN == "" || a.WAN == ""):
		return errors.New("--mode router needs --lan and --wan")
	case a.Mode != "router" && links:
		return errors.New("--lan, --wan and --dmz go with --mode router only")
	case a.Mode != "" && a.Mode != "router" && a.Mode != "standalone" && a.Mode != "bridge":
		return errors.New("--mode is standalone, router or bridge")
	}
	return nil
}
