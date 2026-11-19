//go:build !router

package main

// The full profile (Pi, x86-64, ARM boxes): the Go runtime defaults stay as they are.

import "io"

const profileName = "full"

func applyProfile(func(string) string, func(int) int, func(int64) int64, func(int) int, io.Writer) {}
