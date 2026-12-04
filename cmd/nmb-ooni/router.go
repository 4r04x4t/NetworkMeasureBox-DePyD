//go:build router

// Command nmb-ooni does not exist on the router build (package M-13: general build only).
package main

import "os"

func main() { os.Exit(2) }
