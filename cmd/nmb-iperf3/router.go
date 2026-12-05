//go:build router

// Command nmb-iperf3 does not exist on the router build.
package main

import "os"

func main() { os.Exit(2) }
