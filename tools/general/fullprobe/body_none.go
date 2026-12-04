//go:build !nmbprobe && !router

package main

import (
	"io"

	"nmb/internal/routerd"
	"nmb/internal/sandbox"
)

// hasBody: a build without the tag nmbprobe has no way into the daemon body.
const hasBody = false

// runBody of a build without the tag nmbprobe: the daemon body cannot be reached without the
// proof of the filter, so there is nothing to run.
func runBody(sandbox.State, routerd.Deps) int { return exitNoBody }

// runStatus of a build without the tag nmbprobe: no client either.
func runStatus(routerd.StatusDeps) int { return exitNoBody }

// runResults of a build without the tag nmbprobe: no client either.
func runResults(routerd.ResultsDeps) int { return exitNoBody }

// runSpeedTest of a build without the tag nmbprobe: no client either.
func runSpeedTest(routerd.SpeedDepsCLI) int { return exitNoBody }

// runDirect of a build without the tag nmbprobe: no foreground speed test either.
func runDirect(io.Writer, io.Writer) int { return exitNoBody }
