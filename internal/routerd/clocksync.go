package routerd

import (
	"io/fs"
	"os"
	"syscall"
	"time"
)

// The clock-sync state (brief RT-1043b section 4, 3.7; F-04d 4.9.1, where it is a proposal).
// It stands in for the platform's ClockSync (owner N-17/P-10; brief 13, B-4).
//
// Two sources may say "synchronised", and nothing else does:
//
//   - kernel: adjtimex(2) with no mode bit set (read only, no privilege) returns a state that
//     is not TIME_ERROR and a status word without STA_UNSYNC.
//   - ntpd: busybox ntpd on OpenWrt 22.03 never clears STA_UNSYNC (field bug FIX-clock, brief
//     U-B5). It runs "-S /usr/sbin/ntpd-hotplug" after a stratum change, a step and every
//     11 min while it keeps the clock; OpenWrt forwards that to /etc/hotplug.d/ntp, where
//     NMB's 90-nmbd (run by procd as root) writes ntpMarker on a stratum below 16 and removes
//     it on "unsync". The marker counts only when it is a regular file (not a link) owned by
//     root, writable by no one else, and its mtime is at most ntpMarkerFresh old and not in
//     the future. /var/run is tmpfs: a boot starts without it.
//
// It never claims a sync that is not there: an absent, stale or foreign marker is ignored.

// linux/timex.h.
const (
	timeError = 5      // TIME_ERROR: clock not synchronised
	staUnsync = 0x0040 // STA_UNSYNC
)

// ntpMarker is the file 90-nmbd writes; ntpMarkerFresh is how old its mtime may be. busybox
// re-runs the script at least every 11 min while it is synchronised ("periodic", at the next
// clock update), so 2 h leaves room for long poll intervals and missed events.
const (
	ntpMarker      = "/var/run/nmb-ntp-synced"
	ntpMarkerFresh = 2 * time.Hour
)

// The sources of the record's clock_sync_source.
const (
	SyncSourceKernel = "kernel"
	SyncSourceNTPD   = "ntpd"
	SyncSourceNone   = "none"
)

// clockSources are what the sync decision reads (the tests' seam).
type clockSources struct {
	adjtimex func(*syscall.Timex) (int, error)
	lstat    func(string) (fs.FileInfo, error)
	now      func() time.Time // the wall clock (CLOCK_REALTIME), compared with an mtime
	marker   string
}

func systemClockSources() clockSources {
	return clockSources{adjtimex: syscall.Adjtimex, lstat: os.Lstat, now: time.Now, marker: ntpMarker}
}

// ClockSynced tells whether the clock is synchronised. known is false only when neither
// source can say so and the kernel cannot be asked.
func ClockSynced() (synced, known bool) {
	synced, known, _ = systemClockSources().state()
	return synced, known
}

// ClockSyncSource is the source that says synchronised now: kernel, ntpd or none.
func ClockSyncSource() string {
	_, _, src := systemClockSources().state()
	return src
}

// clockSynced is the kernel's answer alone.
func clockSynced(adjtimex func(*syscall.Timex) (int, error)) (synced, known bool) {
	var tx syscall.Timex // Modes 0: read only
	state, err := adjtimex(&tx)
	if err != nil {
		return false, false
	}
	return state != timeError && tx.Status&staUnsync == 0, true
}

// state decides: the kernel first, then the ntpd marker.
func (c clockSources) state() (synced, known bool, source string) {
	ksynced, kknown := clockSynced(c.adjtimex)
	if ksynced {
		return true, true, SyncSourceKernel
	}
	if c.markerFresh() {
		return true, true, SyncSourceNTPD
	}
	return false, kknown, SyncSourceNone
}

// markerFresh is true only for a root-owned regular marker, writable by root alone, with an
// mtime in [now-ntpMarkerFresh, now].
func (c clockSources) markerFresh() bool {
	if c.lstat == nil || c.now == nil || c.marker == "" {
		return false
	}
	fi, err := c.lstat(c.marker)
	if err != nil {
		return false
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o022 != 0 {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != 0 {
		return false
	}
	age := c.now().Sub(fi.ModTime())
	return age >= 0 && age <= ntpMarkerFresh
}
