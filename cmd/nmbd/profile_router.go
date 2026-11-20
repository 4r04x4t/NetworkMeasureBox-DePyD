//go:build router

package main

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"nmb/internal/sandbox"
)

// The router profile (package RT-1043a, brief RT-1043 5.2): the Go build for the 32 MiB
// TL-WR1043ND v1 runs with one P and a 5 MiB soft memory limit unless the environment sets a
// valid GOMAXPROCS or GOMEMLIMIT itself. An invalid value does not drop the router limit: the
// router value is applied and a warning written (package RT-1043a2). GOGC 50 is set here too, not
// in the init script: under ujail only named variables reach the program, and one place cannot
// drift from another (package RT-1043a3, brief 8.1). Only the modules of the
// brief's 3.4 set are linked into this build; files that need net/http or TLS carry //go:build !router.

const (
	profileName        = "router"
	routerMaxProcs     = 1
	routerMemoryLimitB = 5 << 20
	routerGCPercent    = 50
	// routerOOMScoreAdj: nmbd is picked before netifd, dropbear or hostapd when memory runs out
	// (RT-1043a3 8.1, A3-R25). Raising one's own value needs no privilege.
	routerOOMScoreAdj = "500"
)

// sandboxMode: the router build installs its own seccomp filter (RT-1043a3 B2, A3-R11).
const sandboxMode = sandbox.On

// applyProfile sets the router limits through the given setters; getenv decides whether the
// environment already chose a valid value (a valid explicit setting always wins).
// It also makes time.Local UTC (records are UTC; RT-1043a3 8.2, A3-R31) and writes the
// oom_score_adj through writeOOM; a failed write is reported and the start goes on.
func applyProfile(getenv func(string) string, setProcs func(int) int, setLimit func(int64) int64, setGC func(int) int, writeOOM func(string) error, warn io.Writer) {
	time.Local = time.UTC
	if err := writeOOM(routerOOMScoreAdj); err != nil {
		_, _ = fmt.Fprintf(warn, "nmbd: setting oom_score_adj %s: %v\n", routerOOMScoreAdj, err)
	}
	if v := getenv("GOMAXPROCS"); !validMaxProcs(v) {
		warnInvalid(warn, "GOMAXPROCS", v, strconv.Itoa(routerMaxProcs))
		setProcs(routerMaxProcs)
	}
	if v := getenv("GOMEMLIMIT"); !validMemLimit(v) {
		warnInvalid(warn, "GOMEMLIMIT", v, strconv.Itoa(routerMemoryLimitB)+"B")
		setLimit(routerMemoryLimitB)
	}
	if v := getenv("GOGC"); !validGOGC(v) {
		warnInvalid(warn, "GOGC", v, strconv.Itoa(routerGCPercent))
		setGC(routerGCPercent)
	}
}

// validGOGC: the values the Go runtime accepts in GOGC ("off" or a whole number).
func validGOGC(v string) bool {
	if v == "off" {
		return true
	}
	_, err := strconv.Atoi(v)
	return err == nil
}

// warnInvalid reports a set but unusable value; an unset one is the normal case and silent.
func warnInvalid(warn io.Writer, name, value, used string) {
	if value == "" {
		return
	}
	_, _ = fmt.Fprintf(warn, "nmbd: %s=%q is not valid; using the router value %s\n", name, value, used)
}

func validMaxProcs(v string) bool {
	n, err := strconv.Atoi(v)
	return err == nil && n > 0
}

func validMemLimit(v string) bool {
	if v == "off" {
		return true
	}
	// the unit suffixes the Go runtime accepts in GOMEMLIMIT (longest first)
	for _, s := range []string{"KiB", "MiB", "GiB", "TiB", "B"} {
		if strings.HasSuffix(v, s) {
			v = strings.TrimSuffix(v, s)
			break
		}
	}
	n, err := strconv.ParseInt(v, 10, 64)
	return err == nil && n >= 0
}
