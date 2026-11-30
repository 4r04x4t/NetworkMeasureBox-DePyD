package nmbdlink

import (
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"nmb/internal/clock"
)

// The boot source of the bot: the same two kernel files nmbd reads (internal/routerd's
// bootsrc.go, whose reasons hold here too), read the same way, so that the record's boot stamp
// and this reader's compare. It is a copy and not an import: the bot links nothing of nmbd's
// daemon (brief D1).
//
// Unknown stays unknown: a file that is missing, unreadable, too long or not of its form gives
// false, never a zero or a made-up id; every record is then "unknown" to the bot.

// The kernel's files (proc(5)).
const (
	bootIDPath = "/proc/sys/kernel/random/boot_id"
	uptimePath = "/proc/uptime"
)

const (
	bootIDTextLen    = 36 // a UUID in its text form, 8-4-4-4-12
	maxProcBytes     = 128
	maxUptimeSeconds = 9_000_000_000 // inside a time.Duration
	centisPerSecond  = 100
)

// BootFiles reads the boot facts from two files.
type BootFiles struct{ IDPath, UptimePath string }

// NewBootSource is the boot source of the machine. It opens nothing until it is asked.
func NewBootSource() clock.BootSource {
	return BootFiles{IDPath: bootIDPath, UptimePath: uptimePath}
}

// BootID is the boot id as the kernel writes it; false when it cannot be read or is no UUID.
func (b BootFiles) BootID() (string, bool) {
	text, ok := readWhole(b.IDPath)
	id := strings.TrimSuffix(text, "\n")
	if !ok || !uuidText(id) {
		return "", false
	}
	return id, true
}

// Boottime is the time since boot: the first field of the uptime file, "<seconds>.<two
// digits>" followed by a space.
func (b BootFiles) Boottime() (time.Duration, bool) {
	text, ok := readWhole(b.UptimePath)
	field, _, cut := strings.Cut(text, " ")
	sec, centis, dot := strings.Cut(field, ".")
	if !ok || !cut || !dot || len(centis) != 2 || !digits(sec) || !digits(centis) {
		return 0, false
	}
	s, err := strconv.ParseInt(sec, 10, 64)
	c, _ := strconv.ParseInt(centis, 10, 64)
	if err != nil || s > maxUptimeSeconds {
		return 0, false
	}
	return time.Duration(s)*time.Second + time.Duration(c)*(time.Second/centisPerSecond), true
}

// readWhole reads a whole file of at most maxProcBytes; false when it cannot be read, is empty
// or is longer.
func readWhole(path string) (string, bool) {
	f, err := os.Open(path) // #nosec G304 -- a constant kernel file, or a test's fixture
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxProcBytes+1))
	if err != nil || len(b) == 0 || len(b) > maxProcBytes {
		return "", false
	}
	return string(b), true
}

func digits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

// uuidText: 8-4-4-4-12 lower-case hex digits.
func uuidText(s string) bool {
	if len(s) != bootIDTextLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		dash := i == 8 || i == 13 || i == 18 || i == 23
		hex := s[i] >= '0' && s[i] <= '9' || s[i] >= 'a' && s[i] <= 'f'
		if dash != (s[i] == '-') || (!dash && !hex) {
			return false
		}
	}
	return true
}
