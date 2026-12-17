//go:build !router

package wifi

import (
	"io"
	"strings"
	"sync"

	"nmb/internal/redact"
)

const maxWPALine = 4096

// wpaLogWriter wraps wpa_supplicant's stdout/stderr so every emitted line has SSIDs and
// unicast MAC/BSSID values redacted before reaching systemd's journal.
type wpaLogWriter struct {
	mu  sync.Mutex
	dst io.Writer
	sc  *redact.Scrubber
	buf []byte
}

func newWPALogWriter(dst io.Writer) *wpaLogWriter {
	sc, _ := redact.BuildScrubber(redact.ProfileLLM, nil)
	return &wpaLogWriter{dst: dst, sc: sc}
}

func (w *wpaLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, b := range p {
		if b == '\n' {
			w.emitLine(string(w.buf), true)
			w.buf = w.buf[:0]
			continue
		}
		w.buf = append(w.buf, b)
		if len(w.buf) >= maxWPALine {
			w.emitLine(string(w.buf), true)
			w.buf = w.buf[:0]
		}
	}
	return len(p), nil
}

func (w *wpaLogWriter) Flush() {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) == 0 {
		return
	}
	w.emitLine(string(w.buf), true)
	w.buf = w.buf[:0]
}

func (w *wpaLogWriter) emitLine(line string, nl bool) {
	if w.dst == nil {
		return
	}
	line = strings.TrimSuffix(line, "\r")
	red := redactWPALine(line, w.sc)
	if nl {
		red += "\n"
	}
	_, _ = io.WriteString(w.dst, red)
}

func redactWPALine(line string, sc *redact.Scrubber) string {
	out := maskQuotedSSID(line)
	if sc != nil {
		return string(sc.Scrub(nil, []byte(out)))
	}
	return out
}

func maskQuotedSSID(s string) string {
	var b strings.Builder
	cur := 0
	for {
		vs, ve, ok := findQuotedSSID(s, cur)
		if !ok {
			if cur == 0 {
				return s
			}
			b.WriteString(s[cur:])
			return b.String()
		}
		b.WriteString(s[cur:vs])
		b.WriteString("<redacted>")
		cur = ve
	}
}

func findQuotedSSID(s string, from int) (valStart, valEnd int, ok bool) {
	for i := from; i+6 <= len(s); i++ {
		q, vs, matched := ssidMatchAt(s, i)
		if matched {
			return vs, scanClosingQuote(s, vs, q), true
		}
	}
	return 0, 0, false
}

func ssidMatchAt(s string, i int) (q byte, vs int, ok bool) {
	if i > 0 && isAlphaNum(s[i-1]) {
		return 0, 0, false
	}
	if !strings.EqualFold(s[i:i+4], "ssid") || (s[i+4] != ' ' && s[i+4] != '=') {
		return 0, 0, false
	}
	q = s[i+5]
	if q != '\'' && q != '"' {
		return 0, 0, false
	}
	return q, i + 6, true
}

func scanClosingQuote(s string, vs int, q byte) int {
	for j := vs; j < len(s); j++ {
		if s[j] == '\\' && j+1 < len(s) {
			j++
			continue
		}
		if s[j] == q {
			return j
		}
	}
	return len(s)
}

func isAlphaNum(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}
