//go:build !router

package main

// The full profile (Pi, x86-64, ARM boxes): the Go runtime defaults stay as they are.

import (
	"io"

	"nmb/internal/sandbox"
)

const profileName = "full"

// sandboxMode: the filter stays off outside the router build until Q-A3-1 is answered.
const sandboxMode = sandbox.Off

func applyProfile(func(string) string, func(int) int, func(int64) int64, func(int) int, func(string) error, io.Writer) {
}
