package remote

import (
	"errors"
	"strconv"
	"time"
	"unicode/utf8"

	obslog "nmb/internal/obs/log"
)

// RFC 5424 values (brief 3.5.5, 3.5.7).
const (
	facilityDaemon = 3  // log lines
	facilityAudit  = 13 // log audit (RFC 5424 table 1)
	severityNotice = 5  // every audit record
	appMax         = 48 // APP-NAME
	msgIDMax       = 32 // MSGID
	hostMax        = 255
	UDPMax         = 2048 // one datagram (brief 3.5.5)
	bom            = "\xef\xbb\xbf"
	auditApp       = "maint"
	nilValue       = "-"
	timeLayout     = "2006-01-02T15:04:05.000Z"
)

// printable keeps the printable US-ASCII characters of RFC 5424's header fields (33-126), cut to
// n; an empty result is the NILVALUE.
func printable(s string, n int) string {
	b := make([]byte, 0, min(len(s), n))
	for i := 0; i < len(s) && len(b) < n; i++ {
		if c := s[i]; c >= 33 && c <= 126 {
			b = append(b, c)
		}
	}
	if len(b) == 0 {
		return nilValue
	}
	return string(b)
}

// stamp is TIMESTAMP: the line's time when it is the form this library writes (RFC 3339, UTC,
// milliseconds, "Z"; RFC 5424 6.2.3), else the NILVALUE, never a value the grammar refuses.
func stamp(ts string) string {
	t, err := time.Parse(timeLayout, ts)
	if err != nil || t.Format(timeLayout) != ts {
		return nilValue
	}
	return ts
}

// header is "<PRI>1 TIMESTAMP HOSTNAME APP-NAME PROCID MSGID - " (STRUCTURED-DATA is the
// NILVALUE); withMsg adds MSG.
func header(facility, severity int, ts, host, app string, pid int, msgID string) []byte {
	b := make([]byte, 0, 128)
	b = append(b, '<')
	b = strconv.AppendInt(b, int64(facility*8+severity), 10)
	b = append(b, ">1 "...)
	b = append(b, stamp(ts)...)
	b = append(b, ' ')
	b = append(b, printable(host, hostMax)...)
	b = append(b, ' ')
	b = append(b, printable(app, appMax)...)
	b = append(b, ' ')
	b = strconv.AppendInt(b, int64(pid), 10)
	b = append(b, ' ')
	b = append(b, printable(msgID, msgIDMax)...)
	return append(b, " - "...)
}

// withMsg appends MSG to a header: after the BOM when it is UTF-8 (MSG-UTF8, RFC 5424 6.4), as
// MSG-ANY without the BOM otherwise.
func withMsg(h, msg []byte) []byte {
	if utf8.Valid(msg) {
		h = append(h, bom...)
	}
	return append(h, msg...)
}

// LogMessage is the RFC 5424 message of a log line: facility daemon, the severity of the level,
// TIMESTAMP the line's time, APP-NAME the component, PROCID the pid, MSGID the event code cut to
// 32, MSG the JSON line byte for byte (without its "\n").
func LogMessage(l obslog.RemoteLine, host string) []byte {
	h := header(facilityDaemon, l.Level.Priority(), string(l.Time), host, l.Comp, l.PID, l.Event)
	line := l.Line
	if n := len(line); n > 0 && line[n-1] == '\n' {
		line = line[:n-1]
	}
	return withMsg(h, line)
}

// ErrDatagram is the answer when not even the shortened line fits a datagram.
var ErrDatagram = errors.New("remote: the line does not fit a datagram")

// Datagram is the UDP form (RFC 5426, at most 2,048 bytes): the message as it is when it fits;
// otherwise the line without values and stack, then err and msg cut by the text rule with cut set
// (log.ShortenLine), never cut inside the JSON.
func Datagram(l obslog.RemoteLine, host string) ([]byte, error) {
	m := LogMessage(l, host)
	if len(m) <= UDPMax {
		return m, nil
	}
	h := header(facilityDaemon, l.Level.Priority(), string(l.Time), host, l.Comp, l.PID, l.Event)
	short, err := obslog.ShortenLine(l.Line, UDPMax-len(h)-len(bom))
	if err != nil || len(h)+len(bom)+len(short) > UDPMax {
		return nil, ErrDatagram
	}
	return withMsg(h, short), nil
}

// OctetFrame is the TCP and TLS framing: MSG-LEN SP SYSLOG-MSG (RFC 6587 3.4.1, RFC 5425).
func OctetFrame(msg []byte) []byte {
	b := strconv.AppendInt(make([]byte, 0, len(msg)+8), int64(len(msg)), 10)
	b = append(b, ' ')
	return append(b, msg...)
}

// AuditMessage is the RFC 5424 message of an audit record (brief 3.5.7): facility log audit,
// severity notice, TIMESTAMP the record's ts, APP-NAME maint, MSGID the action code, MSG the
// record byte for byte as written to the local segment (not re-encoded, not scrubbed again, so
// the remote copy carries the same hash).
func AuditMessage(line []byte, tsMS int64, action, host string, pid int) []byte {
	ts := time.UnixMilli(tsMS).UTC().Format(timeLayout)
	h := header(facilityAudit, severityNotice, ts, host, auditApp, pid, action)
	return withMsg(h, line)
}
