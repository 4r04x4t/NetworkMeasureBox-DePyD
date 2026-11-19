//go:build race

package main

// raceBuild: the binary runs under the race detector (the hostile-input tests skip, see
// skipUnderRace).
const raceBuild = true
