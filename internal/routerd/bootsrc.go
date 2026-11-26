package routerd

import (
	"os"
	"time"

	"nmb/internal/clock"
)

// The boot source of the router build (brief RT-1043b section 4, B-R20; F-04d 4.9.1). It stands
// in for the platform's System (owner N-17/P-10; brief 13, B-4) and is replaced, not extended,
// when that lands.
//
//	BootID    the kernel's boot id file, a random UUID made once per boot
//	Boottime  the first field of the kernel's uptime file: seconds since boot with two decimals,
//	          the kernel's CLOCK_BOOTTIME (it goes on while the machine sleeps)
//
// The brief names clock_gettime(CLOCK_BOOTTIME) "through the syscall package". Go's syscall
// package has no such function for Linux, and the raw call needs a pointer made with unsafe,
// which no file of this package may import since the second check of RT-1043b1 (unsafe could
// forge the proof of the seccomp filter). The uptime file gives the same clock in steps of
// 10 ms through open, read and close, which the filter allows already: no new system call,
// no unsafe. Both ends of the status path (the daemon and "nmbd --status") read it the same
// way, so their stamps compare.
//
// Unknown stays unknown: a file that is missing, unreadable, too long or not of its form gives
// false, never a zero or a made-up id.

// The kernel's files (proc(5)).
const (
	bootIDPath = "/proc/sys/kernel/random/boot_id"
	uptimePath = "/proc/uptime"
)

const (
	// bootIDTextLen is the length of the boot id: a UUID in its text form, 8-4-4-4-12.
	bootIDTextLen = 36
	// maxProcBytes bounds what is read of either file.
	maxProcBytes = 128
	// maxUptimeSeconds keeps the uptime inside a time.Duration (about 292 years of nanoseconds).
	maxUptimeSeconds = 9_000_000_000
	centisPerSecond  = 100
)

// bootFiles reads the boot facts from two files.
type bootFiles struct{ idPath, uptimePath string }

// NewBootSource is the boot source of the machine. It opens nothing until it is asked.
func NewBootSource() clock.BootSource { return bootFiles{idPath: bootIDPath, uptimePath: uptimePath} }

// BootID is the boot id as the kernel writes it, lower-case; false when it cannot be read or
// is not a UUID.
func (b bootFiles) BootID() (string, bool) {
	text, ok := readWhole(b.idPath, maxProcBytes)
	if !ok {
		return "", false
	}
	id := trimNewline(text)
	if !uuidText(id) {
		return "", false
	}
	return id, true
}

// Boottime is the time since boot; false when the file cannot be read or is not of its form.
func (b bootFiles) Boottime() (time.Duration, bool) {
	text, ok := readWhole(b.uptimePath, maxProcBytes)
	if !ok {
		return 0, false
	}
	return parseUptime(text)
}

// readWhole reads a whole file of at most limit bytes; false when it cannot be read, is empty
// or is longer.
func readWhole(path string, limit int) (string, bool) {
	f, err := os.Open(path) // #nosec G304 -- a constant kernel file, or a test's fixture
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()
	return readBounded(f, limit)
}

// byteReader is the part of a file readBounded needs.
type byteReader interface{ Read([]byte) (int, error) }

// readBounded reads r to its end; false when it is empty, longer than limit or fails.
func readBounded(r byteReader, limit int) (string, bool) {
	buf := make([]byte, limit+1)
	n := 0
	for n < len(buf) {
		m, err := r.Read(buf[n:])
		n += m
		if err != nil || m == 0 {
			break
		}
	}
	if n == 0 || n > limit {
		return "", false
	}
	return string(buf[:n]), true
}

// trimNewline drops one line feed at the end.
func trimNewline(s string) string {
	if n := len(s); n > 0 && s[n-1] == '\n' {
		return s[:n-1]
	}
	return s
}

// uuidText: 8-4-4-4-12 lower-case hex digits.
func uuidText(s string) bool {
	if len(s) != bootIDTextLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		switch i {
		case 8, 13, 18, 23:
			if s[i] != '-' {
				return false
			}
		default:
			if !lowerHex(s[i]) {
				return false
			}
		}
	}
	return true
}

func lowerHex(c byte) bool { return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' }

// parseUptime reads the first field of the uptime file, "<seconds>.<two digits>" followed by
// a space. Anything else is unknown.
func parseUptime(text string) (time.Duration, bool) {
	i := 0
	var sec int64
	for ; i < len(text) && text[i] >= '0' && text[i] <= '9'; i++ {
		sec = sec*10 + int64(text[i]-'0')
		if sec > maxUptimeSeconds {
			return 0, false
		}
	}
	// at least one digit, the point, two digits, the space
	if i == 0 || len(text) < i+4 || text[i] != '.' || text[i+3] != ' ' {
		return 0, false
	}
	hi, lo := text[i+1], text[i+2]
	if hi < '0' || hi > '9' || lo < '0' || lo > '9' {
		return 0, false
	}
	centis := int64(hi-'0')*10 + int64(lo-'0')
	return time.Duration(sec)*time.Second + time.Duration(centis)*(time.Second/centisPerSecond), true
}
