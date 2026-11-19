//go:build router

package main

// The router profile (package RT-1043a, brief RT-1043 5.2): the Go build for the 32 MiB
// TL-WR1043ND v1 runs with one P and a 5 MiB soft memory limit unless the environment sets
// GOMAXPROCS or GOMEMLIMIT itself. Only the modules of the brief's 3.4 set are linked into
// this build; files that need net/http or TLS carry //go:build !router.

const (
	profileName        = "router"
	routerMaxProcs     = 1
	routerMemoryLimitB = 5 << 20
)

// applyProfile sets the router limits through the given setters; getenv decides whether the
// environment already chose a value (an explicit setting always wins).
func applyProfile(getenv func(string) string, setProcs func(int) int, setLimit func(int64) int64) {
	if getenv("GOMAXPROCS") == "" {
		setProcs(routerMaxProcs)
	}
	if getenv("GOMEMLIMIT") == "" {
		setLimit(routerMemoryLimitB)
	}
}
