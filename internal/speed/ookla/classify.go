//go:build !router

package ookla

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Class is the outcome class of one program run (brief 4.7).
type Class string

// The classes Classify gives.
const (
	ClassOK             Class = "ok"
	ClassPartial        Class = "partial"
	ClassNoResult       Class = "no_result"
	ClassRefused        Class = "refused"
	ClassServerNotFound Class = "server_not_found"
	ClassNetwork        Class = "network"
	ClassTermsRequired  Class = "terms_required"
	ClassBadOutput      Class = "bad_output"
	ClassEngineError    Class = "engine_error"
)

// exitRefused is Ookla's refusal exit code (S-07: 489 of 489 refusals).
const exitRefused = 173

// Recorded message forms (S-06, S-07).
var (
	networkTexts = []string{"Configuration - ", "Couldn't connect", "Timeout was reached", "Network is unreachable",
		"No route to host", "Failed to resolve"}
	noticeTexts = []string{"You may only use this Speedtest software", "Do you accept the license",
		"Ookla collects certain data", "GDPR"}
)

const (
	limitText    = "Limit reached"
	acceptedText = "License acceptance recorded"
	noServers    = "No servers defined"
)

// Classify gives every (exit, stdout, stderr) exactly one class, checked from the top of the
// brief's table (4.7): only exit 173 or a "Limit reached" error line is a refusal (KF-0226);
// any non-zero exit no other row names is engine_error, never bad_output. Pure.
func Classify(exit int, stdout, stderr []byte) Class {
	msgs := messages(stdout, stderr)
	if exit == exitRefused || anyPrefix(msgs, limitText) {
		return ClassRefused
	}
	if exit != 0 {
		return classifyFailure(msgs, string(stderr)+string(stdout))
	}
	res, err := parseResult(stdout)
	if err != nil {
		return ClassBadOutput
	}
	switch d, u := res.down != nil, res.up != nil; {
	case d && u:
		return ClassOK
	case d || u:
		return ClassPartial
	}
	return ClassNoResult
}

func classifyFailure(msgs []string, all string) Class {
	switch {
	case anyContains(msgs, noServers):
		return ClassServerNotFound
	case anyContainsList(msgs, networkTexts):
		return ClassNetwork
	case containsAny(all, noticeTexts) && !strings.Contains(all, acceptedText):
		return ClassTermsRequired
	}
	return ClassEngineError
}

// Anomaly reports whether this is a refusal with only one of its two recorded signs (an event, brief 4.7).
func Anomaly(exit int, stdout, stderr []byte) bool {
	return (exit == exitRefused) != anyPrefix(messages(stdout, stderr), limitText)
}

// logLine is the program's JSON log line.
type logLine struct {
	Type    string `json:"type"`
	Level   string `json:"level"`
	Message string `json:"message"`
}

// messages are the program's error messages in both forms: JSON log lines and plain
// "[time] [error] text" lines (S-07), the leading bracket groups removed.
func messages(stdout, stderr []byte) []string {
	var out []string
	for _, b := range [][]byte{stderr, stdout} {
		for _, line := range bytes.Split(b, []byte{'\n'}) {
			if m, ok := lineMessage(bytes.TrimSpace(line)); ok {
				out = append(out, m)
			}
		}
	}
	return out
}

// lineMessage is one line's message: a JSON log line's, or a plain line's text; other JSON
// (the result) and empty lines have none.
func lineMessage(line []byte) (string, bool) {
	if len(line) == 0 {
		return "", false
	}
	if line[0] != '{' {
		return plainMessage(string(line)), true
	}
	var l logLine
	if json.Unmarshal(line, &l) != nil || l.Type != "log" {
		return "", false
	}
	return strings.TrimSpace(l.Message), true
}

func plainMessage(s string) string {
	for strings.HasPrefix(s, "[") {
		i := strings.IndexByte(s, ']')
		if i < 0 {
			break
		}
		s = strings.TrimSpace(s[i+1:])
	}
	if t, ok := strings.CutPrefix(s, "Error:"); ok {
		s = strings.TrimSpace(t)
	}
	return s
}

func anyPrefix(msgs []string, p string) bool {
	for _, m := range msgs {
		if strings.HasPrefix(m, p) {
			return true
		}
	}
	return false
}

func anyContains(msgs []string, p string) bool {
	for _, m := range msgs {
		if strings.Contains(m, p) {
			return true
		}
	}
	return false
}

func anyContainsList(msgs []string, ps []string) bool {
	for _, p := range ps {
		if anyContains(msgs, p) {
			return true
		}
	}
	return false
}

func containsAny(s string, ps []string) bool {
	for _, p := range ps {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}
