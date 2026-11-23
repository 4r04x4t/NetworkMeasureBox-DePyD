package minute

import (
	"errors"
	"net/netip"
	"strconv"
	"strings"
)

// The file format of minute summaries, version 1 (docs/cli/nmbd.md, "Probe minute files").
// A file starts with the line Header; every other line is one target's minute:
//
//	<minute> <target> <sent> <lost> <rtt_min_us> <rtt_avg_us> <rtt_max_us> <rtt_p95_us> <jitter_us> <jitter_rfc3550_us>
//
// parted by one space and ended by "\n". minute is the minute's start in seconds since
// 1970-01-01 UTC; target is the address as netip prints it; the counts and figures are decimal
// whole numbers; a figure that was not measured is "-" (no answer in the minute: no round trip;
// fewer than two answers: no jitter; before the second answer of a run: no RFC 3550 value).
// Lines are in the order the minutes finished. A reader takes the version from the header and
// refuses a file whose header it does not know.
const (
	Header    = "#nmb-probe-minutes/1"
	fieldsV1  = 10
	absent    = "-"
	minuteSec = 60
)

// LineMax bounds one line: 11 digits of minute, an IPv6 address (39), eight figures of at
// most 10 digits, the separators.
const LineMax = 11 + 1 + 39 + 8*(10+1) + 1

// AppendLine appends the line of s for the target address to b.
func AppendLine(b []byte, s Summary, target netip.Addr) []byte {
	b = strconv.AppendInt(b, s.Minute*minuteSec, 10)
	b = append(b, ' ')
	b = target.AppendTo(b)
	b = appendNum(b, uint64(s.Sent), true) // #nosec G115 -- a count, not negative
	b = appendNum(b, uint64(s.Lost), true) // #nosec G115 -- a count, not negative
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

// ErrLine is the error of a line that is not a version 1 line.
var ErrLine = errors.New("minute: not a line of format 1")

// ParseLine reads one line of format 1 (without its "\n") into a summary and its target.
// Summary.Target is 0.
func ParseLine(line string) (Summary, netip.Addr, error) {
	f := strings.Split(line, " ")
	if len(f) != fieldsV1 {
		return Summary{}, netip.Addr{}, ErrLine
	}
	sec, err := strconv.ParseInt(f[0], 10, 64)
	if err != nil || sec < 0 || sec%minuteSec != 0 {
		return Summary{}, netip.Addr{}, ErrLine
	}
	addr, err := netip.ParseAddr(f[1])
	if err != nil {
		return Summary{}, netip.Addr{}, ErrLine
	}
	s := Summary{Minute: sec / minuteSec}
	var n [8]uint32
	var has [8]bool
	for i := range n {
		if n[i], has[i], err = parseNum(f[2+i], i < 2); err != nil {
			return Summary{}, netip.Addr{}, ErrLine
		}
	}
	s.Sent, s.Lost = int(n[0]), int(n[1])
	if s.Lost > s.Sent || has[2] != has[3] || has[2] != has[4] || has[2] != has[5] {
		return Summary{}, netip.Addr{}, ErrLine
	}
	s.HasRTT, s.Min, s.Avg, s.Max, s.P95 = has[2], n[2], n[3], n[4], n[5]
	s.HasJitter, s.Jitter = has[6], n[6]
	s.HasRFC3550, s.RFC3550 = has[7], n[7]
	return s, addr, nil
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
