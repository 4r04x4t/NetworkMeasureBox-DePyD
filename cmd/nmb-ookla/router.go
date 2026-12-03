//go:build router

// Command nmb-ookla does not exist on the router build (package M-10, D-01).
package main

import "os"

func main() { os.Exit(2) }
