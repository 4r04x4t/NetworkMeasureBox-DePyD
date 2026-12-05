//go:build !router

package nmbcli

import (
	"encoding/json"
	"fmt"
	"strings"
)

// logLine is one line of /api/dev/logs: the service and its scrubbed log record.
type logLine struct {
	Service string          `json:"service"`
	Record  json.RawMessage `json:"record"`
}

// logRecord is the part of a record the text form prints.
type logRecord struct {
	Time  string `json:"time"`
	Level string `json:"level"`
	Msg   string `json:"msg"`
}

// showLogs prints the newest -n lines, oldest first (the web sorts them by time), as text or
// JSON; the services that did not answer go to stderr (text) or the JSON's "unavailable".
func showLogs(d Deps, c call, bodies [][]byte) int {
	var page struct {
		Lines       []logLine `json:"lines"`
		Unavailable []string  `json:"unavailable"`
	}
	if json.Unmarshal(bodies[0], &page) != nil {
		return refuseAnswer(d, c)
	}
	if len(page.Lines) > c.opt.lines {
		page.Lines = page.Lines[len(page.Lines)-c.opt.lines:]
	}
	if page.Lines == nil {
		page.Lines = []logLine{}
	}
	if page.Unavailable == nil {
		page.Unavailable = []string{}
	}
	if c.json {
		return writeJSON(d, page)
	}
	for _, l := range page.Lines {
		_, _ = fmt.Fprintln(d.Stdout, logText(l))
	}
	if len(page.Unavailable) > 0 {
		_, _ = fmt.Fprintf(d.Stderr, "nmb-cli: logs: no answer from: %s\n", oneLine(strings.Join(page.Unavailable, ", ")))
	}
	return ExitOK
}

// logText is "time  LEVEL  service  message" on one line.
func logText(l logLine) string {
	var r logRecord
	if json.Unmarshal(l.Record, &r) != nil {
		return oneLine(l.Service + "  " + string(l.Record))
	}
	if len(r.Time) > logTimeShort {
		r.Time = strings.Replace(r.Time[:logTimeShort], "T", " ", 1)
	}
	parts := []string{r.Time, strings.ToUpper(r.Level), l.Service, r.Msg}
	return oneLine(strings.Join(parts, "  "))
}
