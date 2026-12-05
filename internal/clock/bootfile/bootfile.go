// Package bootfile is a clock.BootSource read from two files (moved from internal/routerd,
// package LOGFIX item 4, so that the services' logs get the boot id too).
package bootfile

import (
	"os"
	"time"
)

// Files is a boot source read from two files:
//
//	IDPath      the kernel's boot id file, a random UUID made once per boot
//	UptimePath  the kernel's uptime file; its first field is CLOCK_BOOTTIME in seconds with two
//	            decimals
//
// Unknown stays unknown: a file that is missing, unreadable, too long or not of its form gives
// false, never a zero or a made-up id. It opens nothing until it is asked.
type Files struct{ IDPath, UptimePath string }

// The kernel's files (proc(5)).
const (
	KernelBootIDPath = "/proc/sys/kernel/random/boot_id"
	KernelUptimePath = "/proc/uptime"
)

const (
	// bootIDTextLen is the length of the boot id: a UUID in its text form, 8-4-4-4-12.
	bootIDTextLen = 36
	// MaxProcBytes bounds what is read of either file.
	MaxProcBytes = 128
	// maxUptimeSeconds keeps the uptime inside a time.Duration (about 292 years of nanoseconds).
	maxUptimeSeconds = 9_000_000_000
	centisPerSecond  = 100
)

// BootID is the boot id as the kernel writes it, lower-case; false when it cannot be read or
// is not a UUID.
func (b Files) BootID() (string, bool) {
	text, ok := ReadWhole(b.IDPath, MaxProcBytes)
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
func (b Files) Boottime() (time.Duration, bool) {
	text, ok := ReadWhole(b.UptimePath, MaxProcBytes)
	if !ok {
		return 0, false
	}
	return parseUptime(text)
}

// ReadWhole reads a whole file of at most limit bytes; false when it cannot be read, is empty
// or is longer.
func ReadWhole(path string, limit int) (string, bool) {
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

// Names of the copies a unit binds into a service's run folder, for units whose
// ProcSubset=pid hides the kernel's files (BindReadOnlyPaths=/proc/sys/kernel/random/boot_id:
// <run>/boot_id /proc/uptime:<run>/uptime): a bind mount of a /proc file stays live.
const (
	BoundBootID = "boot_id"
	BoundUptime = "uptime"
)

// Service is the boot source of a service: the copies bound into dir ("": none), then the
// kernel's files. Each answer comes from the first pair that gives one.
func Service(dir string) Either {
	kernel := Files{IDPath: KernelBootIDPath, UptimePath: KernelUptimePath}
	if dir == "" {
		return Either{kernel}
	}
	return Either{Files{IDPath: dir + "/" + BoundBootID, UptimePath: dir + "/" + BoundUptime}, kernel}
}

// Either asks its sources in order.
type Either []Files

// BootID is the first source's boot id that can be read.
func (e Either) BootID() (string, bool) {
	for _, f := range e {
		if id, ok := f.BootID(); ok {
			return id, true
		}
	}
	return "", false
}

// Boottime is the first source's time since boot that can be read.
func (e Either) Boottime() (time.Duration, bool) {
	for _, f := range e {
		if d, ok := f.Boottime(); ok {
			return d, true
		}
	}
	return 0, false
}
