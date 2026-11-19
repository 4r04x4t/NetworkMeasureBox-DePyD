// Package speclimits holds the limits of the spec form (spec/meta/limits.json, brief F-07 4.15.2)
// as constants that tools/specgen generates, so every spec tool reads one copy of them. The gate
// regenerates the file and compares it (specgen -check).
package speclimits

//go:generate go run nmb/tools/specgen -root ../../.. tools/speccheck/speclimits/limits_gen.go
