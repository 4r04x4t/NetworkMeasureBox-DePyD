//go:build router

// Command nmb-capture does not exist on the router build.
package main

import "os"

func main() { os.Exit(2) }
