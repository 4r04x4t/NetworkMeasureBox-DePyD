package log

import (
	"io"
	"net/netip"
	"strings"

	"nmb/internal/ipc"
	"nmb/internal/statefile"
)

// The adapter for standard-library output (brief 3.1.8, C03-R09): code that logs through the log
// package (net/http's ErrorLog, which reports panics it recovered in a handler) is routed into
// the component's logger, event lib_log, at info; only a recovered handler panic is warn. The
// repeat key is values.key: the message with every address (and address and port) replaced by
// <addr> and cut to 200 bytes, so "TLS handshake error from <addr>: EOF" of changing clients is
// one repeated line. The raw text goes only into a debug line.
const (
	eventLibLog   = "lib_log"
	eventLibRaw   = "lib_log_raw"
	panicPrefix   = "http: panic serving"
	adapterKeyMax = 200
	addrToken     = "<addr>"
)

// StdWriter returns a writer for log.New (S-01 sets http.Server.ErrorLog to it). Each Write is
// one message, as the log package writes them.
func (l *Logger) StdWriter() io.Writer { return stdWriter{l: l} }

type stdWriter struct{ l *Logger }

func (w stdWriter) Write(p []byte) (int, error) {
	w.l.libLine(string(p))
	return len(p), nil
}

func (l *Logger) libLine(raw string) {
	raw = strings.TrimRight(raw, "\n")
	key := cutRaw(withoutAddrs(raw), adapterKeyMax)
	if strings.HasPrefix(raw, panicPrefix) {
		l.log(LevelWarn, eventLibLog, key, libError(raw), false, []Field{Str("key", key)})
	} else {
		l.log(LevelInfo, eventLibLog, key, nil, false, []Field{Str("key", key)})
	}
	l.log(LevelDebug, eventLibRaw, "standard library output", nil, false, []Field{Str("raw", raw)})
}

type libError string

func (e libError) Error() string { return string(e) }

// withoutAddrs replaces every token that parses as an address, or an address and port, by
// <addr> (net/netip); punctuation around a token stays.
func withoutAddrs(s string) string {
	fields := strings.Split(s, " ")
	for i, f := range fields {
		core := strings.TrimRight(strings.TrimLeft(f, "("), ":,;)")
		if core == "" {
			continue
		}
		if _, err := netip.ParseAddrPort(core); err == nil {
			fields[i] = strings.Replace(f, core, addrToken, 1)
		} else if _, err := netip.ParseAddr(strings.Trim(core, "[]")); err == nil {
			fields[i] = strings.Replace(f, core, addrToken, 1)
		}
	}
	return strings.Join(fields, " ")
}

// StateFileNotice writes one "absent" line of statefile's strict reader (brief 3.11.4,
// O-F04-345): one line per change of a file's state, with the repeat suppression.
func (l *Logger) StateFileNotice(n statefile.Notice) {
	lvl := LevelWarn
	if n.Level == statefile.LevelInfo {
		lvl = LevelInfo
	}
	fs := []Field{Str("file", n.File), Maybe(Code("reason", string(n.Reason)), n.Reason != "")}
	l.log(lvl, n.Event, "a state file changed between present and absent", nil, false, fs)
}

// IPCNotice writes one line of the IPC server (C-03a: codes and the peer's uid only, never a
// frame's content).
func (l *Logger) IPCNotice(n ipc.Notice) {
	fs := []Field{Uint("uid", uint64(n.UID)), Maybe(Code("verb", n.Verb), n.Verb != ""),
		Maybe(Code("code", string(n.Code)), n.Code != "")}
	l.log(LevelWarn, n.Event, "the IPC server refused or ended a connection", nil, false, fs)
}
