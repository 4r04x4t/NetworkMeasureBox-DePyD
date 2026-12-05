package tier

import (
	"context"
	"sync"
	"testing"
	"time"
)

// Reason is why a test did not run: a code from a fixed set (5.7.2, 5.4.1 point 4).
type Reason string

// The reasons.
const (
	ReasonTierNotInRun     Reason = "tier-not-in-run"
	ReasonBoxScope         Reason = "not-a-box-test"
	ReasonUserNSRefused    Reason = "user-namespaces-refused"
	ReasonNewuidmapMissing Reason = "newuidmap-missing"
	ReasonNoSubordinateIDs Reason = "no-subordinate-ids"
	ReasonNewuidmapRefused Reason = "newuidmap-write-refused-eperm"
	ReasonLockHeld         Reason = "lock-held"
	ReasonMemory           Reason = "memory"
	ReasonDiskSpace        Reason = "disk-space"
	ReasonKnobUnset        Reason = "knob-unset"
	ReasonKVMNotUsable     Reason = "kvm-not-usable"
	ReasonModuleNotLoaded  Reason = "module-not-loaded"
	ReasonDebianDisk       Reason = "debian-disk-changed-since-built"
	ReasonProfileMissing   Reason = "profile-missing"
	ReasonImageChecksum    Reason = "image-checksum"
	// ReasonHostToolMissing: a program, device or knob of the machine the test needs is not
	// there (/usr/bin/iperf3, /dev/ppp, NMB_OPENVPN_BIN). The full gate refuses it; only a host
	// run (tools/test.sh with NMB_GATE_HOST_RUN=1, owner rule: change nothing on the host)
	// accepts it, named and counted in the log.
	ReasonHostToolMissing Reason = "host-tool-missing"
	// ReasonNotProductBuild: the test binary is not built the way the product is (the race
	// detector, or cgo where glibc's threads register rseq), and the test checks the product's
	// own system calls under its seccomp filter. Run B (CGO_ENABLED=0, no -race) runs it.
	ReasonNotProductBuild Reason = "not-product-build"
)

// Reasons lists every reason.
func Reasons() []Reason {
	return []Reason{ReasonTierNotInRun, ReasonBoxScope, ReasonUserNSRefused, ReasonNewuidmapMissing,
		ReasonNoSubordinateIDs, ReasonNewuidmapRefused, ReasonLockHeld, ReasonMemory, ReasonDiskSpace,
		ReasonKnobUnset, ReasonKVMNotUsable, ReasonModuleNotLoaded, ReasonDebianDisk,
		ReasonProfileMissing, ReasonImageChecksum, ReasonHostToolMissing, ReasonNotProductBuild}
}

// knownReason reports whether r is one of Reasons().
func knownReason(r Reason) bool {
	for _, k := range Reasons() {
		if r == k {
			return true
		}
	}
	return false
}

// RealDeadline returns a context on the real clock that exists only to fail a hung test: when d
// passes, the test fails with "test hung after d" and then the context is done. It never decides
// a result; the code under test bounds its own I/O by its Clock (5.8).
func RealDeadline(t testing.TB, d time.Duration) context.Context {
	t.Helper()
	out, cancelOut := context.WithCancel(context.Background())
	real, cancelReal := context.WithTimeout(context.Background(), d)
	var mu sync.Mutex
	ended := false
	go func() {
		<-real.Done()
		mu.Lock()
		if !ended && real.Err() == context.DeadlineExceeded {
			t.Errorf("tier: test hung after %v", d)
		}
		mu.Unlock()
		cancelOut()
	}()
	t.Cleanup(func() {
		mu.Lock()
		ended = true
		mu.Unlock()
		cancelReal()
		cancelOut()
	})
	return out
}
