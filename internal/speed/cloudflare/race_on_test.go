//go:build !router && race

package cloudflare

// raceBuild: the race detector allocates on its own; allocation counts are not checked.
const raceBuild = true
