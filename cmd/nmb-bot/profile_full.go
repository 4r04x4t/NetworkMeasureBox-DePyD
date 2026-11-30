//go:build !router

package main

import "io"

// Every build but the router's has no bot (brief D1): its options are usage errors, as nmbd's
// router options are in the full build.

func startDaemon(_, stderr io.Writer) int      { return notInBuild("--daemon", stderr) }
func startSetSecret(_, stderr io.Writer) int   { return notInBuild("--set-secret", stderr) }
func startClearSecret(_, stderr io.Writer) int { return notInBuild("--clear-secret", stderr) }
func startPair(_, stderr io.Writer) int        { return notInBuild("--pair", stderr) }
func startCheck(_, stderr io.Writer) int       { return notInBuild("--check", stderr) }
