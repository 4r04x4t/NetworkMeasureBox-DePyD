package tier

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Row is one line of testbed.tsv: what a test did, where, and on what (5.7.3; REQ-TS-0011,
// REQ-CT-0002). Results of the namespace and guest tiers are simulated.
type Row struct {
	Package   string
	Test      string
	Tier      string
	Result    string // pass, fail, not-run
	Reason    Reason
	Detail    string
	Feature   string
	Profile   string // guest profile, or "netns"
	Image     string // image SHA-256 (guest)
	Accel     string // KVM or TCG (guest)
	Kernel    string // kernel release the test ran on (netns, guest)
	Simulated bool
}

// Summary is what Report found.
type Summary struct {
	Rows []Row
	// Violations fail the run: in the namespace run a test that ran without its own NMB-TIER
	// netns line, or that was skipped without an NMB-NOT-RUN line (5.4.1 (c): its code ran in
	// the host's network namespace); in every run an NMB-NOT-RUN line with a reason outside the
	// fixed set (5.7.2).
	Violations []string
	// SilentSkips are tests skipped without an NMB-NOT-RUN line, in every run. They are rows too
	// (not run, reason ReasonUnrecorded), never dropped and never counted as passed (5.7.3).
	SilentSkips []string
}

// ReasonUnrecorded is the reason Report gives a test that was skipped without an NMB-NOT-RUN
// line. It is not one of Reasons(): no test can declare it.
const ReasonUnrecorded Reason = "skipped-without-not-run-line"

// event is one record of `go test -json`.
type event struct {
	Action  string
	Package string
	Test    string
	Output  string
}

// maxLine bounds one line of the JSON stream.
const maxLine = 1 << 20

// Report reads a `go test -json` stream. mode is the tier of the run; in the netns run every
// top-level test that passed or failed must have printed its NMB-TIER netns line.
func Report(r io.Reader, mode string) (Summary, error) {
	st := newState()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), maxLine)
	for sc.Scan() {
		var e event
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return Summary{}, fmt.Errorf("tier report: line is not a go test -json event: %w", err)
		}
		st.add(e)
	}
	if err := sc.Err(); err != nil {
		return Summary{}, fmt.Errorf("tier report: %w", err)
	}
	return st.summary(mode), nil
}

type key struct{ pkg, test string }

type reportState struct {
	tierLines map[key]Row
	notRun    map[key]Row // by the name of the test that printed the line, subtests included
	results   map[key]string
	subSkips  map[key][]string // skipped subtests, by their top-level test
}

func newState() *reportState {
	return &reportState{tierLines: map[key]Row{}, notRun: map[key]Row{}, results: map[key]string{}, subSkips: map[key][]string{}}
}

func (s *reportState) add(e event) {
	if e.Test == "" {
		return
	}
	k := key{e.Package, topLevel(e.Test)}
	switch e.Action {
	case "output":
		// A line counts only for the test that printed it (its test= field names that test).
		if row, ok := parseNotRun(e.Output); ok && topLevel(row.Test) == k.test {
			row.Package = e.Package
			s.notRun[key{e.Package, e.Test}] = row
		} else if row, ok := parseTier(e.Output); ok && topLevel(row.Test) == k.test {
			row.Package = e.Package
			s.tierLines[k] = row
		}
	case "pass", "fail", "skip":
		if !strings.Contains(e.Test, "/") {
			s.results[k] = e.Action
		} else if e.Action == "skip" {
			s.subSkips[k] = append(s.subSkips[k], e.Test)
		}
	}
}

func topLevel(test string) string {
	name, _, _ := strings.Cut(test, "/")
	return name
}

func (s *reportState) summary(mode string) Summary {
	var sum Summary
	for k, res := range s.results {
		if res == "skip" {
			sum.addSkip(k, s, mode)
			continue
		}
		if row, ok := s.subtestNotRun(k); ok && res == "pass" {
			sum.Rows = append(sum.Rows, s.withFacts(k, row))
			continue
		}
		row, ok := s.tierLines[k]
		if !ok {
			row = Row{Package: k.pkg, Test: k.test, Tier: TierUnit}
		}
		if mode == TierNetns && (!ok || row.Tier != TierNetns) {
			sum.Violations = append(sum.Violations, k.pkg+" "+k.test+": ran without its NMB-TIER netns line")
		}
		row.Test = k.test
		row.Result = res
		sum.Rows = append(sum.Rows, row)
	}
	sort.Slice(sum.Rows, func(i, j int) bool {
		return sum.Rows[i].Package+" "+sum.Rows[i].Test < sum.Rows[j].Package+" "+sum.Rows[j].Test
	})
	sort.Strings(sum.Violations)
	sort.Strings(sum.SilentSkips)
	return sum
}

// addSkip lists a skipped test: with its NMB-NOT-RUN line, or as a silent skip.
func (sum *Summary) addSkip(k key, s *reportState, mode string) {
	name := k.pkg + " " + k.test
	row, ok := s.notRun[k]
	if !ok {
		sum.SilentSkips = append(sum.SilentSkips, name)
		if mode == TierNetns {
			sum.Violations = append(sum.Violations, name+": skipped without an NMB-NOT-RUN line")
		}
		row = Row{Package: k.pkg, Test: k.test, Tier: "-", Result: "not-run", Reason: ReasonUnrecorded}
	} else {
		if !knownReason(row.Reason) {
			sum.Violations = append(sum.Violations, name+": not-run reason "+strconv.Quote(string(row.Reason))+" is not in the fixed set")
		}
		row = s.withFacts(k, row)
	}
	row.Test = k.test
	sum.Rows = append(sum.Rows, row)
}

// subtestNotRun: a passed top-level test one of whose subtests skipped with its own NMB-NOT-RUN
// line did not run as a whole (5.7.3: a not-run test is never counted as passed). Its row is the
// first such subtest's line, named after the top-level test, the subtest in the detail.
func (s *reportState) subtestNotRun(k key) (Row, bool) {
	for _, sub := range s.subSkips[k] {
		if row, ok := s.notRun[key{k.pkg, sub}]; ok && row.Test == sub {
			row.Test, row.Detail = k.test, "subtest "+sub+": "+row.Detail
			return row, true
		}
	}
	return Row{}, false
}

// withFacts gives a not-run row the profile and kernel of the test's own NMB-TIER line, when the
// test printed one before it ended not run (REQ-CT-0002: what it would have run on).
func (s *reportState) withFacts(k key, row Row) Row {
	if tl, ok := s.tierLines[k]; ok {
		if row.Profile == "" {
			row.Profile = tl.Profile
		}
		if row.Kernel == "" {
			row.Kernel = tl.Kernel
		}
	}
	return row
}

// fieldPattern finds key=value fields; a value is a quoted string or has no space.
const fieldPattern = `([a-z]+)=("(?:[^"\\]|\\.)*"|\S*)`

func fields(s string) map[string]string {
	out := map[string]string{}
	for _, m := range regexp.MustCompile(fieldPattern).FindAllStringSubmatch(s, -1) {
		v := m[2]
		if strings.HasPrefix(v, `"`) {
			if u, err := strconv.Unquote(v); err == nil {
				v = u
			}
		}
		out[m[1]] = v
	}
	return out
}

func parseNotRun(out string) (Row, bool) {
	i := strings.Index(out, MarkNotRun+" ")
	if i < 0 {
		return Row{}, false
	}
	f := fields(out[i+len(MarkNotRun):])
	row := Row{Test: f["test"], Tier: f["tier"], Result: "not-run", Reason: Reason(f["reason"]),
		Detail: f["detail"], Feature: f["feature"]}
	row.Simulated = row.Tier == TierNetns || row.Tier == TierGuest
	return row, row.Test != "" && row.Tier != ""
}

func parseTier(out string) (Row, bool) {
	i := strings.Index(out, MarkTier+" ")
	if i < 0 {
		return Row{}, false
	}
	rest := strings.TrimSpace(out[i+len(MarkTier)+1:])
	tierName, _, _ := strings.Cut(rest, " ")
	f := fields(rest)
	row := Row{Test: f["test"], Tier: tierName, Feature: f["features"], Profile: f["profile"],
		Image: f["image"], Accel: f["accel"], Kernel: f["kernel"]}
	if tierName == TierNetns && row.Profile == "" {
		row.Profile = TierNetns
	}
	row.Simulated = tierName == TierNetns || tierName == TierGuest
	return row, row.Test != "" && tierName != ""
}

// WriteTSV writes the rows with a header line.
func WriteTSV(w io.Writer, rows []Row) error {
	if _, err := fmt.Fprintln(w, "package\ttest\ttier\tresult\treason\tdetail\tfeature\tprofile\timage\taccel\tkernel\tsimulated"); err != nil {
		return err
	}
	for _, r := range rows {
		sim := "no"
		if r.Simulated {
			sim = "yes"
		}
		cols := []string{r.Package, r.Test, r.Tier, r.Result, string(r.Reason), r.Detail, r.Feature,
			r.Profile, r.Image, r.Accel, r.Kernel, sim}
		for i, c := range cols {
			cols[i] = strings.NewReplacer("\t", " ", "\n", " ").Replace(c)
		}
		if _, err := fmt.Fprintln(w, strings.Join(cols, "\t")); err != nil {
			return err
		}
	}
	return nil
}
