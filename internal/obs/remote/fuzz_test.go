package remote

import (
	"bytes"
	"testing"
	"time"
)

// FuzzParseTarget: remote_target from the settings: no panic; an accepted target has a port and
// a host of its kind.
func FuzzParseTarget(f *testing.F) {
	for _, s := range []string{"syslog+tls://" + reservedHost() + ":6514", "syslog+udp://[2001:db8::1]:514", "collector", "", "syslog+tcp://192.0.2.1"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		tg, err := ParseTarget(s)
		if err != nil || tg.Kind == KindOff || tg.Kind == KindCollector {
			return
		}
		if tg.Port < 1 || tg.Port > 65535 || tg.Host == "" || len(s) > targetMax {
			t.Fatalf("%q gave %+v", s, tg)
		}
	})
}

// FuzzAuditFields: an audit record handed over by P-05: refused or one JSON object with ts and a
// printable action of at most 32 characters.
func FuzzAuditFields(f *testing.F) {
	f.Add([]byte(`{"seq":1,"ts":1,"action":"maintenance_on"}`))
	f.Fuzz(func(t *testing.T, line []byte) {
		_, action, err := auditFields(line)
		if err != nil {
			return
		}
		if len(line) > AuditLineMax || len(action) > auditActionMax || printable(action, auditActionMax) != action {
			t.Fatalf("accepted %q", line)
		}
		ts, _, _ := auditFields(line)
		p, err := parse5424(AuditMessage(line, ts, action, "box", 7))
		want := stamp(time.UnixMilli(ts).UTC().Format(timeLayout))
		if err != nil || p.pri != facilityAudit*8+severityNotice || p.app != auditApp || p.msgID != action || p.ts != want ||
			!bytes.Equal(p.msg, line) || !p.hasBOM {
			t.Fatalf("audit message of %q: %+v %v", line, p, err)
		}
	})
}

// FuzzOctetFrame: two frames back to back read back by the strict RFC 6587 reader give both
// messages unchanged, whatever bytes they hold (digits and spaces, a newline, a frame inside).
func FuzzOctetFrame(f *testing.F) {
	f.Add([]byte("<30>1 - - - - - - a"), []byte("12 <13>1 x\n3 abc"))
	f.Fuzz(func(t *testing.T, a, b []byte) {
		if len(a) == 0 || len(b) == 0 {
			return // a message always has its header
		}
		got, err := readFrames(append(OctetFrame(a), OctetFrame(b)...))
		if err != nil || len(got) != 2 || !bytes.Equal(got[0], a) || !bytes.Equal(got[1], b) {
			t.Fatalf("%q %q read back as %q: %v", a, b, got, err)
		}
	})
}
