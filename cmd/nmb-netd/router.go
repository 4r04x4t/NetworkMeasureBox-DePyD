//go:build router

// Command nmb-netd does not exist on the router build: the router image's network work is N-03's.
package main

import "os"

func main() { os.Exit(2) }
