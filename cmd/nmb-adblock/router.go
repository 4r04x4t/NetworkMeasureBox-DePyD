//go:build router

// Command nmb-adblock does not exist on the router build (the router image's blocker comes later).
package main

import "os"

func main() { os.Exit(2) }
