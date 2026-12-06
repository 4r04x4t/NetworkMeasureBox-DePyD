//go:build !router

package nmbcli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The web reads: each command's fixed GET addresses and how its answers are printed.

// Fixed addresses and bounds of the reads.
const (
	latestRows   = 200 // the newest ok rows latest looks through
	mbps         = 1e6
	usPerMs      = 1e3
	timeLayout   = "2006-01-02 15:04"
	logTimeShort = 19 // "2006-01-02T15:04:05" of an RFC 3339 record time
)

// engines are the speed engines' names (speedstore rows' engine).
func engines() []string {
	return []string{"ookla", "cloudflare", "fastcom", "librespeed", "rtr", "iperf3"}
}

// screens are show's screens: each a fixed list of GET addresses (owner reads, no secrets).
func screens() map[string][]string {
	return map[string][]string{
		"home":       {"/api/status"},
		"speed":      {"/api/speed/results"},
		"outages":    {"/api/outages"},
		"events":     {"/api/events"},
		"settings":   {"/api/config"},
		"network":    {"/api/network/settings"},
		"components": {"/api/system/components"},
		"box":        {"/api/box/info"},
		"update":     {"/api/update"},
		"logs":       {"/api/dev/logs"},
		"iperf":      {"/api/iperf/servers"},
	}
}

func screenNames() []string {
	var names []string
	for k := range screens() {
		names = append(names, k)
	}
	slices.Sort(names)
	return names
}

func screenPaths(name string) ([]string, bool) {
	p, ok := screens()[name]
	return p, ok
}

// apiAllowed: api reads only these addresses, exactly (no query, no other host, GET only).
func apiAllowed(path string) bool {
	extra := []string{"/api/dev/log-levels", "/api/config/keys", "/api/system/updates", "/api/report/dossier"}
	if slices.Contains(extra, path) {
		return true
	}
	for _, paths := range screens() {
		if slices.Contains(paths, path) {
			return true
		}
	}
	return false
}

// webPlan is a command's addresses and its printer.
type webPlan struct {
	paths []string
	print func(d Deps, c call, bodies [][]byte) int
}

func planFor(c call) webPlan {
	one := func(p string) webPlan { return webPlan{paths: []string{p}, print: showOne} }
	switch c.name {
	case "latest":
		q := url.Values{"status": {"ok"}, "limit": {strconv.Itoa(latestRows)}}
		return webPlan{paths: []string{"/api/speed/results?" + q.Encode()}, print: showLatest}
	case "logs":
		return webPlan{paths: []string{logsPath(c)}, print: showLogs}
	case "show":
		p, _ := screenPaths(c.arg)
		return webPlan{paths: p, print: showScreen}
	case "api":
		return one(c.arg)
	case "llm":
		if c.arg == "fresh" {
			return webPlan{paths: []string{"/api/dev/llm.md?fresh=1"}, print: showLLM}
		}
		return webPlan{paths: []string{"/api/dev/llm.md"}, print: showLLM}
	}
	return one(map[string]string{
		"status": "/api/status", "speed results": "/api/speed/results", "outages": "/api/outages",
		"config list": "/api/config", "config get": "/api/config", "report": "/api/report/dossier",
		"update": "/api/update",
	}[c.name])
}

// logsPath is /api/dev/logs with the checked service, level and text.
func logsPath(c call) string {
	q := url.Values{}
	if c.arg != "" {
		q.Set("component", c.arg)
	}
	if c.opt.level != "" {
		q.Set("level", c.opt.level)
	}
	if c.opt.grep != "" {
		q.Set("q", c.opt.grep)
	}
	if len(q) == 0 {
		return "/api/dev/logs"
	}
	return "/api/dev/logs?" + q.Encode()
}

func refuseAnswer(d Deps, c call) int {
	_, _ = fmt.Fprintf(d.Stderr, "nmb-cli: %s: refused: bad_answer\n", c.name)
	return ExitFailure
}

func writeJSON(d Deps, v any) int {
	b, err := json.Marshal(v)
	if err != nil {
		return ExitFailure
	}
	_, _ = d.Stdout.Write(append(b, '\n'))
	return ExitOK
}

// showOne prints one answer: JSON as it came (one member for config get), the report as it
// is (in a JSON object with --json).
func showOne(d Deps, c call, bodies [][]byte) int {
	body := bodies[0]
	switch {
	case c.name == "report" && c.json:
		return writeJSON(d, map[string]string{"report": string(body)})
	case c.name == "report":
		_, _ = d.Stdout.Write(body)
		return ExitOK
	case c.name == "config get":
		var all map[string]json.RawMessage
		v, ok := json.RawMessage(nil), false
		if json.Unmarshal(body, &all) == nil {
			v, ok = all[c.arg]
		}
		if !ok {
			_, _ = fmt.Fprintf(d.Stderr, "nmb-cli: config get: refused: unknown_key\n")
			return ExitFailure
		}
		return writeJSON(d, map[string]json.RawMessage{c.arg: v})
	case !json.Valid(body):
		return refuseAnswer(d, c)
	}
	_, _ = d.Stdout.Write(append(bytes.TrimSpace(body), '\n'))
	return ExitOK
}

// showScreen prints {address: answer} for the screen's addresses, as Python's show.
func showScreen(d Deps, c call, bodies [][]byte) int {
	out := map[string]json.RawMessage{}
	for i, p := range c.screenPaths() {
		if !json.Valid(bodies[i]) {
			return refuseAnswer(d, c)
		}
		out[p] = bodies[i]
	}
	return writeJSON(d, out)
}

func (c call) screenPaths() []string {
	p, _ := screenPaths(c.arg)
	return p
}

// speedRow is the part of a speed row latest prints.
type speedRow struct {
	Engine     string  `json:"engine"`
	TS         int64   `json:"ts"`
	DownBps    *int64  `json:"down_bps"`
	UpBps      *int64  `json:"up_bps"`
	PingUs     *int64  `json:"ping_us"`
	ServerName *string `json:"server_name"`
	BoxMode    *string `json:"box_mode"`
	UplinkKind *string `json:"uplink_kind"`
	raw        []byte
}

// newestPerEngine reads the rows (newest first) and keeps each engine's first.
func newestPerEngine(body []byte) (map[string]speedRow, bool) {
	var page struct {
		Results []json.RawMessage `json:"results"`
	}
	if json.Unmarshal(body, &page) != nil {
		return nil, false
	}
	out := map[string]speedRow{}
	for _, raw := range page.Results {
		var r speedRow
		if json.Unmarshal(raw, &r) != nil {
			return nil, false
		}
		if _, seen := out[r.Engine]; !seen {
			r.raw = raw
			out[r.Engine] = r
		}
	}
	return out, true
}

// showLatest prints the newest result of every engine (or of the one asked); an engine
// without a row is null in JSON and "no result yet" in text, never a 0.
func showLatest(d Deps, c call, bodies [][]byte) int {
	rows, ok := newestPerEngine(bodies[0])
	if !ok {
		return refuseAnswer(d, c)
	}
	names := engines()
	if c.arg != "" {
		names = []string{c.arg}
	}
	if c.json {
		out := map[string]json.RawMessage{}
		for _, n := range names {
			out[n] = json.RawMessage("null")
			if r, ok := rows[n]; ok {
				out[n] = r.raw
			}
		}
		return writeJSON(d, out)
	}
	printLatest(d.Stdout, names, rows)
	return ExitOK
}

func printLatest(w io.Writer, names []string, rows map[string]speedRow) {
	_, _ = fmt.Fprintf(w, "%-11s %-16s %9s %8s %8s  %-20s %s\n", "engine", "time", "down Mbps", "up Mbps", "ping ms", "mode/uplink", "server")
	for _, n := range names {
		r, ok := rows[n]
		if !ok {
			_, _ = fmt.Fprintf(w, "%-11s %s\n", n, "no result yet")
			continue
		}
		server := ""
		if r.ServerName != nil {
			server = oneLine(*r.ServerName)
		}
		_, _ = fmt.Fprintf(w, "%-11s %-16s %9s %8s %8s  %-20s %s\n", n, time.UnixMilli(r.TS).Format(timeLayout),
			scaled(r.DownBps, mbps), scaled(r.UpBps, mbps), scaled(r.PingUs, usPerMs), setupOf(r), server)
	}
}

// setupOf is the row's box mode and uplink codes ("standalone/ethernet"; package SETUPCOL),
// "--" for a part not known.
func setupOf(r speedRow) string {
	part := func(p *string) string {
		if p == nil || *p == "" {
			return "--"
		}
		return oneLine(*p)
	}
	return part(r.BoxMode) + "/" + part(r.UplinkKind)
}

// scaled is v/div with one decimal, "--" when not measured.
func scaled(v *int64, div float64) string {
	if v == nil {
		return "--"
	}
	return strconv.FormatFloat(float64(*v)/div, 'f', 1, 64)
}

// oneLine keeps a served text on one line without control characters (a terminal's escapes).
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return ' '
		}
		return r
	}, s)
}

// showLLM prints the AI summary's Markdown (the answer's JSON as it came with --json).
func showLLM(d Deps, c call, bodies [][]byte) int {
	var doc struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(bodies[0], &doc) != nil || doc.Text == "" {
		return refuseAnswer(d, c)
	}
	if c.json {
		_, _ = d.Stdout.Write(append(bytes.TrimSpace(bodies[0]), '\n'))
		return ExitOK
	}
	_, _ = io.WriteString(d.Stdout, doc.Text)
	return ExitOK
}

// llmViaSocket is root's llm: nmbd makes a fresh summary (diag.llm) and the text is printed; with
// --json as the web route's {name, text}. Without the socket it refuses, never prints nothing.
func llmViaSocket(d Deps, c call) int {
	if d.Socket.LLM == nil {
		_, _ = fmt.Fprintf(d.Stderr, "nmb-cli: llm: refused: nmbd's control socket is not wired here (use --web)\n")
		return ExitFailure
	}
	text, err := d.Socket.LLM()
	if err != nil || len(text) == 0 {
		_, _ = fmt.Fprintf(d.Stderr, "nmb-cli: llm: refused: %v\n", orNoText(err))
		return ExitFailure
	}
	if c.json {
		b, _ := json.Marshal(map[string]string{"name": "nmb-llm-summary.md", "text": string(text)})
		_, _ = d.Stdout.Write(append(b, '\n'))
		return ExitOK
	}
	_, _ = d.Stdout.Write(text)
	return ExitOK
}

func orNoText(err error) error {
	if err == nil {
		return errors.New("the daemon gave an empty summary")
	}
	return err
}
