package routerd

import "syscall"

// The clock-sync state of the kernel (brief RT-1043b section 4, 3.7; F-04d 4.9.1, where it is a
// proposal). It stands in for the platform's ClockSync (owner N-17/P-10; brief 13, B-4).
//
// adjtimex(2) with no mode bit set changes nothing and needs no privilege: it returns the
// clock state and fills the status word. The clock counts as synchronised only when the
// kernel says so both ways: the state is not TIME_ERROR and STA_UNSYNC is not set. Whether
// busybox ntpd clears that flag on the router is not known (brief U-B5): until it does, the
// lines keep "clock":"unsynced" and clock_synced stays false. It never claims a sync that
// is not there.

// linux/timex.h.
const (
	timeError = 5      // TIME_ERROR: clock not synchronised
	staUnsync = 0x0040 // STA_UNSYNC
)

// ClockSynced asks the kernel. known is false when it cannot be asked (the call is refused).
func ClockSynced() (synced, known bool) { return clockSynced(syscall.Adjtimex) }

// clockSynced is ClockSynced with the call given (the tests' seam).
func clockSynced(adjtimex func(*syscall.Timex) (int, error)) (synced, known bool) {
	var tx syscall.Timex // Modes 0: read only
	state, err := adjtimex(&tx)
	if err != nil {
		return false, false
	}
	return state != timeError && tx.Status&staUnsync == 0, true
}
