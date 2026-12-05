//go:build router

// Command nmb-wg does not exist on the router build (the router image has no WireGuard server yet).
package main

import "os"

func main() { os.Exit(2) }
