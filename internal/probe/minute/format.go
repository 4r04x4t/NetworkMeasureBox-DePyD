package minute

import (
	"errors"
	"net/netip"
	"strconv"
	"strings"
)

// The file format of minute summaries, version 2 (docs/cli/nmbd.md, "Probe minute files";
// version 1 had no unsendable column and counted a failed send as sent and lost: M-01 round 2).
// A file starts with the line Header; every other line is one target's minute:
//
//	<minute> <target> <sent> <lost> <unsendable> <rtt_min_us> <rtt_avg_us> <rtt_max_us> <rtt_p95_us> <jitter_us> <jitter_rfc3550_us>
//
// parted by one space and ended by "\n". minute is the minute's start in seconds since
// 1970-01-01 UTC; target is the address as netip prints it; the counts and figures are decimal
// whole numbers; a figure that was not measured is "-" (no answer in the minute: no round trip;
// fewer than two answers: no jitter; before the second answer of a run: no RFC 3550 value).
// Lines are in the order the minutes finished. A reader takes the version from the header and
// refuses a file whose header it does not know.
const (
	Header    = "#nmb-probe-minutes/2"
	fieldsV2  = 11
	counts    = 3
	absent    = "-"
	minuteSec = 60
)

// LineMax bounds one line: 11 digits of minute, an IPv6 address (39), nine figures of at
// most 10 digits, the separators.
const LineMax = 11 + 1 + 39 + 9*(10+1) + 1

// AppendLine appends the line of s for the target address to b.
func AppendLine(b []byte, s Summary, target netip.Addr) []byte {
	b = strconv.AppendInt(b, s.Minute*minuteSec, 10)
	b = append(b, ' ')
	b = target.AppendTo(b)
	b = appendNum(b, uint64(s.Sent), true)       // #nosec G115 -- a count, not negative
	b = appendNum(b, uint64(s.Lost), true)       // #nosec G115 -- a count, not negative
	b = appendNum(b, uint64(s.Unsendable), true) // #nosec G115 -- a count, not negative
	for _, v := range []uint32{s.Min, s.Avg, s.Max, s.P95} {
		b = appendNum(b, uint64(v), s.HasRTT)
	}
	b = appendNum(b, uint64(s.Jitter), s.HasJitter)
	b = appendNum(b, uint64(s.RFC3550), s.HasRFC3550)
	return append(b, '\n')
}

func appendNum(b []byte, v uint64, has bool) []byte {
	b = append(b, ' ')
	if !has {
		return append(b, absent...)
	}
	return strconv.AppendUint(b, v, 10)
}

// ErrLine is the error of a line that is not a version 2 line.
var ErrLine = errors.New("minute: not a line of format 2")

// ParseLine reads one line of format 2 (without its "\n") into a summary and its target.
// Summary.Target is 0.
func ParseLine(line string) (Summary, netip.Addr, error) {
	f := strings.Split(line, " ")
	if len(f) != fieldsV2 {
		return Summary{}, netip.Addr{}, ErrLine
	}
	sec, addr, ok := parseHead(f[0], f[1])
	if !ok {
		return Summary{}, netip.Addr{}, ErrLine
	}
	var n [9]uint32
	var has [9]bool
	var err error
	for i := range n {
		if n[i], has[i], err = parseNum(f[2+i], i < counts); err != nil {
			return Summary{}, netip.Addr{}, ErrLine
		}
	}
	s := Summary{Minute: sec / minuteSec, Sent: int(n[0]), Lost: int(n[1]), Unsendable: int(n[2])}
	r := n[counts:]
	h := has[counts:]
	if s.Lost > s.Sent || h[0] != h[1] || h[0] != h[2] || h[0] != h[3] || h[4] && !h[0] {
		return Summary{}, netip.Addr{}, ErrLine
	}
	s.HasRTT, s.Min, s.Avg, s.Max, s.P95 = h[0], r[0], r[1], r[2], r[3]
	s.HasJitter, s.Jitter = h[4], r[4]
	s.HasRFC3550, s.RFC3550 = h[5], r[5]
	return s, addr, nil
}

// parseHead reads the minute (seconds on a minute boundary) and the target, each only in the
// form AppendLine writes.
func parseHead(minute, target string) (int64, netip.Addr, bool) {
	sec, err := strconv.ParseInt(minute, 10, 64)
	if err != nil || sec < 0 || sec%minuteSec != 0 || strconv.FormatInt(sec, 10) != minute {
		return 0, netip.Addr{}, false
	}
	addr, err := netip.ParseAddr(target)
	if err != nil || addr.String() != target {
		return 0, netip.Addr{}, false
	}
	return sec, addr, true
}

// parseNum reads a decimal whole number below 2^32, or "-" when absent is allowed.
func parseNum(f string, required bool) (uint32, bool, error) {
	if f == absent && !required {
		return 0, false, nil
	}
	if f == "" || (len(f) > 1 && f[0] == '0') {
		return 0, false, ErrLine
	}
	v, err := strconv.ParseUint(f, 10, 32)
	if err != nil {
		return 0, false, ErrLine
	}
	return uint32(v), true, nil
}
