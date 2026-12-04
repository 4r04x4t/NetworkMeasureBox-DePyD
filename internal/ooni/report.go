//go:build !router

package ooni

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"time"
)

// The report files' bounds: one measurement line (a web_connectivity line with its bodies is
// tens of KiB), the lines of one file, one file.
const (
	LineMax        = 2 << 20
	MeasurementMax = 5000
	FileMax        = 32 << 20
	startLayout    = "2006-01-02 15:04:05"
)

// The outcome of one measurement (data, never text).
const (
	OutcomeOK      = "ok"
	OutcomeAnomaly = "anomaly"
	OutcomeFailed  = "failed" // the test did not reach a verdict
)

// Measurement is one line of miniooni's report as the page shows it: facts only (the
// experiment, its input, when, the outcome and the blocking type OONI names), no guessed motive.
type Measurement struct {
	Test     string    `json:"test"`
	Input    string    `json:"input,omitempty"`
	Start    time.Time `json:"start"`
	Outcome  string    `json:"outcome"`
	Category string    `json:"category,omitempty"`
	ASN      string    `json:"-"`
	CC       string    `json:"-"`
}

type lineJSON struct {
	TestName string          `json:"test_name"`
	Input    *string         `json:"input"`
	Start    string          `json:"measurement_start_time"`
	ASN      string          `json:"probe_asn"`
	CC       string          `json:"probe_cc"`
	TestKeys json.RawMessage `json:"test_keys"`
}

// keysJSON are the members of test_keys a verdict is read from, each typed.
type keysJSON struct {
	Blocking     json.RawMessage `json:"blocking"` // false, a blocking type, or null
	Failure      *string         `json:"failure"`
	Tampering    json.RawMessage `json:"tampering"` // a bool, or an object of bools
	TgHTTP       *bool           `json:"telegram_http_blocking"`
	TgTCP        *bool           `json:"telegram_tcp_blocking"`
	TgWeb        *string         `json:"telegram_web_status"`
	WaReg        *string         `json:"registration_server_status"`
	WaWeb        *string         `json:"whatsapp_web_status"`
	WaEndpoints  *string         `json:"whatsapp_endpoints_status"`
	SignalStatus *string         `json:"signal_backend_status"`
	FbTCP        *bool           `json:"facebook_tcp_blocking"`
	FbDNS        *bool           `json:"facebook_dns_blocking"`
}

var (
	errLine    = errors.New("ooni: report line refused")
	reASN      = regexp.MustCompile(`^AS[0-9]{1,10}$`)
	reCC       = regexp.MustCompile(`^[A-Z]{2}$`)
	reBlocking = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
)

// ParseReport reads a report file strictly: every line one measurement of a known experiment
// with a valid time, address and country codes, a bounded printable input and an object of
// test keys; a refused line or a passed bound refuses the file.
func ParseReport(r io.Reader) ([]Measurement, error) {
	sc := bufio.NewScanner(io.LimitReader(r, FileMax+1))
	sc.Buffer(make([]byte, 0, 64<<10), LineMax)
	var out []Measurement
	read := 0
	for sc.Scan() {
		read += len(sc.Bytes()) + 1
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		if len(out) == MeasurementMax || read > FileMax {
			return nil, errLine
		}
		m, err := ParseLine(sc.Bytes())
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if sc.Err() != nil {
		return nil, errLine
	}
	return out, nil
}

// ParseLine reads one measurement line.
func ParseLine(b []byte) (Measurement, error) {
	var j lineJSON
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(&j); err != nil || dec.More() || !KnownExperiment(j.TestName) {
		return Measurement{}, errLine
	}
	at, err := time.Parse(startLayout, j.Start)
	if err != nil || !reASN.MatchString(j.ASN) || !reCC.MatchString(j.CC) {
		return Measurement{}, errLine
	}
	m := Measurement{Test: j.TestName, Start: at.UTC(), ASN: j.ASN, CC: j.CC}
	if j.Input != nil {
		if len(*j.Input) > TargetMax || !printable(*j.Input) {
			return Measurement{}, errLine
		}
		m.Input = *j.Input
	}
	var k keysJSON
	if len(j.TestKeys) == 0 || j.TestKeys[0] != '{' || json.Unmarshal(j.TestKeys, &k) != nil {
		return Measurement{}, errLine
	}
	if m.Outcome, m.Category, err = verdict(j.TestName, k); err != nil {
		return Measurement{}, err
	}
	return m, nil
}

func printable(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}

// verdict is the outcome and blocking type of one measurement, from the keys OONI's own
// pipeline reads for each experiment.
func verdict(test string, k keysJSON) (string, string, error) {
	switch test {
	case "web_connectivity":
		return webVerdict(k.Blocking)
	case "http_invalid_request_line", "http_header_field_manipulation":
		return tamperVerdict(test, k.Tampering)
	case "telegram":
		return flag(test, k.TgHTTP, k.TgTCP, k.TgWeb != nil && *k.TgWeb == "blocked")
	case "whatsapp":
		return flag(test, nil, nil, blocked(k.WaReg, k.WaWeb, k.WaEndpoints))
	case "signal":
		return flag(test, nil, nil, blocked(k.SignalStatus))
	case "facebook_messenger":
		return flag(test, k.FbTCP, k.FbDNS, false)
	}
	if k.Failure != nil { // tor, psiphon: the bootstrap or the reach failed
		return OutcomeAnomaly, test, nil
	}
	return OutcomeOK, "", nil
}

func webVerdict(raw json.RawMessage) (string, string, error) {
	switch t := string(bytes.TrimSpace(raw)); t {
	case "", "null":
		return OutcomeFailed, "", nil
	case "false":
		return OutcomeOK, "", nil
	}
	var s string
	if json.Unmarshal(raw, &s) != nil || !reBlocking.MatchString(s) {
		return "", "", errLine
	}
	return OutcomeAnomaly, s, nil
}

func tamperVerdict(test string, raw json.RawMessage) (string, string, error) {
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return flag(test, &b, nil, false)
	}
	var m map[string]bool
	if json.Unmarshal(raw, &m) != nil || len(m) > 32 {
		return "", "", errLine
	}
	for _, v := range m {
		if v {
			return OutcomeAnomaly, test, nil
		}
	}
	if m == nil {
		return OutcomeFailed, "", nil
	}
	return OutcomeOK, "", nil
}

func flag(test string, a, b *bool, c bool) (string, string, error) {
	if (a != nil && *a) || (b != nil && *b) || c {
		return OutcomeAnomaly, test, nil
	}
	return OutcomeOK, "", nil
}

func blocked(ss ...*string) bool {
	for _, s := range ss {
		if s != nil && *s == "blocked" {
			return true
		}
	}
	return false
}

// Summary is the breakdown of a run: counts per outcome, per blocking type and per experiment,
// and the network OONI saw (address and country code of the last measurement).
type Summary struct {
	Total      int            `json:"total"`
	Anomalies  int            `json:"anomalies"`
	Failed     int            `json:"failed"`
	Categories map[string]int `json:"categories"`
	Tests      map[string]int `json:"tests"`
	ASN        string         `json:"asn,omitempty"`
	CC         string         `json:"cc,omitempty"`
}

// Summarize counts ms.
func Summarize(ms []Measurement) Summary {
	s := Summary{Categories: map[string]int{}, Tests: map[string]int{}}
	for _, m := range ms {
		s.Total++
		s.Tests[m.Test]++
		s.ASN, s.CC = m.ASN, m.CC
		switch m.Outcome {
		case OutcomeAnomaly:
			s.Anomalies++
			s.Categories[m.Category]++
		case OutcomeFailed:
			s.Failed++
		}
	}
	return s
}
