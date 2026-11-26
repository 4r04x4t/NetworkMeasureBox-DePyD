package speedconf

import (
	"strings"
	"testing"
)

// M-04b round 2 (F1): Lost is the first line of the whole file the dialect dropped, or a header
// of a wanted section in another spelling; nil for a file with nothing dropped.
func TestLost(t *testing.T) {
	for name, c := range map[string]struct {
		text, code, section string
		line                int
	}{
		"not UTF-8 in a wanted section":   {"[speedtest]\nschedule_mode = manual\xa0\n", CodeEncoding, "speedtest", 2},
		"not UTF-8 in another section":    {"[web]\nx = \xff\n[speedtest]\n", CodeEncoding, "web", 2},
		"no delimiter":                    {"[iperf]\nenabled\n", CodeIgnoredLine, "iperf", 2},
		"no delimiter in another section": {"[web]\n\nport 80\n", CodeIgnoredLine, "web", 3},
		"a line over 64 KiB":              {"[web]\nx = " + strings.Repeat("a", 65<<10) + "\n[iperf]\n", CodeLineTooLong, "web", 2},
		"a header without its end":        {"[iperf\n", CodeIgnoredLine, "", 1},
		"an option before any header":     {"enabled = true\n[iperf]\n", CodeIgnoredLine, "", 1},
		"another case":                    {"[Iperf]\nenabled = true\n", CodeSectionName, "Iperf", 1},
		"spaces inside the brackets":      {"[iperf]\n[ data_cap ]\n", CodeSectionName, " data_cap ", 2},
		"capitals":                        {"[ISP]\n", CodeSectionName, "ISP", 1},
		"a swallowed header":              {"[web]\nport = 80\n [speedtest]\nschedule_mode = manual\n", CodeIgnoredLine, "web", 3},
		"a swallowed header, other case":  {"[web]\nport = 80\n [SpeedTest]\n", CodeIgnoredLine, "web", 3},
		"the first of two":                {"[web]\nport 80\n[Iperf]\n", CodeIgnoredLine, "web", 2},
	} {
		s := Read(confDir(t, c.text))
		if s.Lost == nil || s.Lost.Code != c.code || s.Lost.Section != c.section || s.Lost.Line != c.line || s.Lost.Key != "" {
			t.Errorf("%s: lost %+v", name, s.Lost)
		}
	}
	for name, text := range map[string]string{
		"an ordinary file":                   fullFile,
		"text after a header":                "[iperf] ; servers\nenabled = true\n",
		"another section's continued value":  "[web]\ntitle = a\n  b\n  [not a section of ours]\n[iperf]\n",
		"another reader's section, any case": "[Web]\nport = 80\n[NETWORK]\n",
		"comments and blank lines":           "# x\n\n; y\n[iperf]\n",
		"a section close to ours, not it":    "[iperfs]\nx = 1\n[speed test]\ny = 2\n",
		"a bracket inside a continued value": "[web]\nrules = [\n  [1, 2]\n  ]\n",
		"an unknown key and a duplicate":     "[iperf]\nbogus = 1\nduration = 5\nduration = 6\n",
	} {
		if s := Read(confDir(t, text)); s.Lost != nil {
			t.Errorf("%s: lost %+v", name, s.Lost)
		}
	}
	if s := Read(confDir(t, "")); s.Lost != nil || s.Sum != 0 || s.State != StateMissing {
		t.Errorf("no file: %+v %d %s", s.Lost, s.Sum, s.State)
	}
}

// M-04b round 2: Sum tells two reads of the file apart: the same bytes give the same hash, a
// file cut at a line end (a valid shorter file) another; a file cut inside a line is a dropped
// line or a refused value.
func TestSumAndTruncation(t *testing.T) {
	const whole = "[iperf]\nautomated_enabled = true\ntarget_host = 192.0.2.10\n[speedtest]\nschedule_quiet = 22:00-06:00\n[data_cap]\ndecision_wired = cap\nwired_mb = 500\n"
	a, b := Read(confDir(t, whole)), Read(confDir(t, whole))
	if a.Sum == 0 || a.Sum != b.Sum || a.Lost != nil || len(a.Issues) != 0 {
		t.Fatalf("the whole file: %d %d %+v %+v", a.Sum, b.Sum, a.Lost, a.Issues)
	}
	// the same length, one byte other: another hash
	if c := Read(confDir(t, strings.Replace(whole, "wired_mb = 500", "wired_mb = 900", 1))); c.Sum == a.Sum || c.Sum == 0 {
		t.Fatalf("a changed byte keeps the hash %d", c.Sum)
	}
	sums := map[uint64]int{a.Sum: len(whole)}
	for cut := len(whole) - 1; cut > 0; cut-- {
		s := Read(confDir(t, whole[:cut]))
		if at, twice := sums[s.Sum]; twice {
			t.Fatalf("the file cut at %d and at %d have one hash", cut, at)
		}
		sums[s.Sum] = cut
		if whole[cut-1] == '\n' {
			continue // cut at a line end: a valid shorter file; only the hash tells
		}
		rest := whole[strings.LastIndexByte(whole[:cut], '\n')+1 : cut]
		complete := strings.ContainsAny(rest, "=]") // "key =", "key = part of the value", "[name]"
		if !complete && s.Lost == nil {
			t.Errorf("cut at %d (%q): a line without its delimiter is not reported", cut, rest)
		}
	}
}
