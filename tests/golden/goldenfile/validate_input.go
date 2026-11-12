package goldenfile

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// kindFields lists the optional input fields each kind may carry (5.1); any other present field
// is refused.
func kindFields(kind string) []string {
	switch kind {
	case KindCall:
		return []string{"call", "args", "now_ms", "db", "file", "meminfo", "tree", "zone", "host", "sinks", "patch", "declare"}
	case KindText:
		return []string{"call", "text"}
	case KindBytes:
		return []string{"call", "hex"}
	case KindCommand:
		return []string{"command", "argv", "now_ms", "host", "declare"}
	case KindExchange:
		return []string{"role", "frames"}
	}
	return nil
}

// presentFields names the optional fields that are set.
func (in *RawInput) presentFields() []string {
	set := map[string]bool{
		"call": in.Call != "", "args": in.Args != nil, "now_ms": in.NowMS != nil, "db": in.DB != "",
		"file": in.File != "", "meminfo": in.Meminfo != "", "tree": in.Tree != "", "zone": in.Zone != "",
		"host": in.Host != nil, "sinks": in.Sinks != nil, "patch": in.Patch != nil, "declare": in.Declare != nil,
		"text": in.Text != nil, "hex": in.Hex != nil, "command": in.Command != "", "argv": in.Argv != nil,
		"role": in.Role != "", "frames": in.Frames != nil,
	}
	var out []string
	for k, v := range set {
		if v {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func (in *RawInput) checkForm() error {
	allowed := kindFields(in.Kind)
	if allowed == nil {
		return fmt.Errorf("input kind %q is not call, text, bytes, command or exchange", in.Kind)
	}
	for _, f := range in.presentFields() {
		if !contains(allowed, f) {
			return fmt.Errorf("input field %q does not belong to kind %q", f, in.Kind)
		}
	}
	switch in.Kind {
	case KindCall:
		return in.checkCall()
	case KindText:
		if in.Text == nil || !reCallName.MatchString(in.Call) {
			return errors.New("a text input needs the parser's name in call, and text")
		}
	case KindBytes:
		if in.Hex == nil || !isLowerHex(*in.Hex) || !reCallName.MatchString(in.Call) {
			return errors.New("a bytes input needs the parser's name in call, and hex: lowercase hex of the wire bytes")
		}
	case KindCommand:
		return in.checkCommand()
	case KindExchange:
		return in.checkExchange()
	}
	return nil
}

func (in *RawInput) checkCall() error {
	if !reCallName.MatchString(in.Call) {
		return fmt.Errorf("call %q is not a call name", in.Call)
	}
	for field, p := range map[string]string{"db": in.DB, "file": in.File, "meminfo": in.Meminfo, "tree": in.Tree} {
		if err := checkInputPath(field, p); err != nil {
			return err
		}
	}
	if in.Zone != "" && !reZone.MatchString(in.Zone) {
		return fmt.Errorf("zone %q is not an IANA zone name", in.Zone)
	}
	if err := checkNow(in.NowMS); err != nil {
		return err
	}
	if err := in.Host.checkForm(); err != nil {
		return err
	}
	if err := in.Sinks.checkForm(); err != nil {
		return err
	}
	for _, p := range in.Patch {
		if err := p.checkForm(); err != nil {
			return err
		}
	}
	return checkDeclare(in.Declare)
}

func (in *RawInput) checkCommand() error {
	if !reCommand.MatchString(in.Command) {
		return fmt.Errorf("command %q is not a command name", in.Command)
	}
	for _, a := range in.Argv {
		if len(a) > maxArgLen || strings.ContainsRune(a, 0) {
			return errors.New("an argument is too long or holds a NUL byte")
		}
	}
	if err := checkNow(in.NowMS); err != nil {
		return err
	}
	if err := in.Host.checkForm(); err != nil {
		return err
	}
	return checkDeclare(in.Declare)
}

func (in *RawInput) checkExchange() error {
	if in.Role != RoleClient && in.Role != RoleServer {
		return fmt.Errorf("role %q is not client or server", in.Role)
	}
	if len(in.Frames) == 0 {
		return errors.New("an exchange needs at least one frame")
	}
	return checkFrames(in.Frames)
}

func checkNow(now *int64) error {
	if now != nil && (*now < 0 || *now > maxSafeInteger) {
		return errors.New("now_ms must lie between 0 and 2^53")
	}
	return nil
}

func checkDeclare(events []Event) error {
	for _, e := range events {
		if err := e.checkForm(); err != nil {
			return err
		}
		if e.Outcome != "" || e.Value != "" {
			return fmt.Errorf("declared event %q carries an outcome or a value", e.Event)
		}
	}
	return nil
}

// checkForm of the host facts: CPU count 1-256, uname fields printable ASCII up to 64 bytes, ids
// 0-65535 (section 9).
func (h *Host) checkForm() error {
	if h == nil {
		return nil
	}
	if h.CPUs != nil && (*h.CPUs < 1 || *h.CPUs > maxCPUs) {
		return fmt.Errorf("host.cpus %d is not 1 to %d", *h.CPUs, maxCPUs)
	}
	for _, a := range h.Affinity {
		if a < 0 || a >= maxCPUs {
			return fmt.Errorf("host.affinity %d is not a CPU number", a)
		}
	}
	if h.Uname != nil && len(h.Uname) != 5 {
		return errors.New("host.uname needs five fields: sysname, nodename, release, version, machine")
	}
	for _, s := range h.texts() {
		if !rePrintASCII.MatchString(s) {
			return fmt.Errorf("host text %q is not 1 to 64 bytes of printable ASCII", s)
		}
	}
	if err := h.checkIDs(); err != nil {
		return err
	}
	return h.checkNumbers()
}

func (h *Host) checkIDs() error {
	for _, v := range []*int{h.UID, h.GID} {
		if v != nil && (*v < 0 || *v > maxID) {
			return fmt.Errorf("host id %d is not 0 to %d", *v, maxID)
		}
	}
	for _, v := range []*int{h.PID, h.PPID} {
		if v != nil && (*v < 1 || *v > maxPID) {
			return fmt.Errorf("host process id %d is out of range", *v)
		}
	}
	return nil
}

func (h *Host) texts() []string {
	out := append([]string{}, h.Uname...)
	if h.Hostname != nil {
		out = append(out, *h.Hostname)
	}
	return out
}

func (h *Host) checkNumbers() error {
	if h.PageSize != nil && *h.PageSize != 4096 && *h.PageSize != 16384 && *h.PageSize != 65536 {
		return fmt.Errorf("host.page_size %d is not 4096, 16384 or 65536", *h.PageSize)
	}
	if h.ClkTck != nil && (*h.ClkTck < 1 || *h.ClkTck > 10000) {
		return errors.New("host.clk_tck out of range")
	}
	if h.Loadavg != nil && len(h.Loadavg) != 3 {
		return errors.New("host.loadavg needs three numbers")
	}
	for _, n := range h.Loadavg {
		if strings.HasPrefix(string(n), "-") {
			return errors.New("host.loadavg must not be negative")
		}
	}
	for name := range h.Sysconf {
		if !reSysconf.MatchString(name) {
			return fmt.Errorf("host.sysconf name %q is not an SC_ name", name)
		}
	}
	return nil
}

func (s *Sinks) checkForm() error {
	if s == nil {
		return nil
	}
	for tool, p := range s.Which {
		if !reToolName.MatchString(tool) || (p != nil && !reAbsPlain.MatchString(*p)) {
			return fmt.Errorf("sinks.which %q: a tool name and an absolute path or null", tool)
		}
	}
	for _, a := range s.Answers {
		if len(a.Argv) == 0 || a.RC < 0 || a.RC > 255 {
			return errors.New("sinks.answers: an argument vector and an exit code 0-255")
		}
	}
	for _, w := range s.Writes {
		if !reAbsPlain.MatchString(w) || strings.Contains(w, "..") || !(strings.HasPrefix(w, "/proc/sys/") || strings.HasPrefix(w, "/sys/")) {
			return fmt.Errorf("sinks.writes %q must lie under /proc/sys/ or /sys/", w)
		}
	}
	return nil
}

func (p Patch) checkForm() error {
	if !reModule.MatchString(p.Module) || !reConstant.MatchString(p.Name) {
		return fmt.Errorf("patch %s.%s is not a module and a constant name", p.Module, p.Name)
	}
	if !reAbsPlain.MatchString(p.Path) || !strings.HasPrefix(p.Path, caseFolder) || strings.Contains(p.Path, "..") {
		return fmt.Errorf("patch %s.%s: the path must lie inside %s", p.Module, p.Name, caseFolder)
	}
	return nil
}

func (c *Case) checkReview() error {
	r := c.Review
	switch r.Verdict {
	case VerdictSame, VerdictPythonWrong, VerdictOpen, VerdictNotComparable:
	default:
		return fmt.Errorf("verdict %q is not same, python_wrong, open or not_comparable", r.Verdict)
	}
	if r.KF == nil || r.CheckedKF == nil || r.RegisterHashes == nil {
		return errors.New("review.kf, review.checked_kf and review.register_hashes must be present")
	}
	if err := checkFaultIDs(r); err != nil {
		return err
	}
	if r.PythonSHA256 != nil && !reSHA256.MatchString(*r.PythonSHA256) {
		return errors.New("review.python_sha256 is not a SHA-256")
	}
	if len(r.Note) > maxNoteLen || len(r.Register) > 200 {
		return errors.New("review.note or review.register too long")
	}
	return c.checkVerdictRules()
}

func checkFaultIDs(r Review) error {
	for _, id := range r.KF {
		if !reFaultID.MatchString(id) {
			return fmt.Errorf("review.kf %q is not a KF id or an F05-Pnn proposal", id)
		}
	}
	for _, id := range r.CheckedKF {
		if !reKFID.MatchString(id) {
			return fmt.Errorf("review.checked_kf %q is not a KF id", id)
		}
		if !reSHA256.MatchString(r.RegisterHashes[id]) {
			return fmt.Errorf("review.register_hashes has no SHA-256 for %s", id)
		}
	}
	if len(r.RegisterHashes) != len(r.CheckedKF) {
		return errors.New("review.register_hashes must hold exactly the ids of review.checked_kf")
	}
	return nil
}

// checkVerdictRules: section 4 rules 2 and 3 in their form part, T-REV-1, and the runs_differ
// rule of 5.3 point 4.
func (c *Case) checkVerdictRules() error {
	r := c.Review
	needsFault := r.Verdict == VerdictPythonWrong || r.Verdict == VerdictNotComparable
	switch {
	case needsFault && len(r.KF) == 0:
		return fmt.Errorf("verdict %s names no KF or proposal id", r.Verdict)
	case r.Verdict == VerdictOpen && strings.TrimSpace(r.Note) == "":
		return errors.New("an open case needs its reason in review.note")
	case r.Verdict != VerdictOpen && (c.Python != nil || c.Input.Kind == KindExchange) && r.PythonSHA256 == nil:
		// Rule 7: the reviewer writes the hash of the python field reviewed (for an exchange,
		// of its recording, which is its Python side); without it the review cannot be checked
		// (T-REV-3 would have nothing to hold the verdict against).
		return fmt.Errorf("verdict %s without review.python_sha256: a review names the python field or recording it saw (rule 7)", r.Verdict)
	case c.Python != nil && c.Python.Differ != nil && r.Verdict != VerdictNotComparable && r.Verdict != VerdictOpen:
		return fmt.Errorf("python runs differ, so the verdict can only be not_comparable or open, not %s", r.Verdict)
	}
	return nil
}

// RunsOf is the four-run rule of 5.3 point 4, in capture order: UTC and Pacific/Chatham with
// hash seeds 0 and 1, or, for an input that declares a zone, that zone with each seed twice.
func RunsOf(zone string) []RunID {
	if zone != "" {
		return []RunID{{zone, 0}, {zone, 0}, {zone, 1}, {zone, 1}}
	}
	return []RunID{{"UTC", 0}, {"UTC", 1}, {"Pacific/Chatham", 0}, {"Pacific/Chatham", 1}}
}

func (c *Case) checkProvenance() error {
	p := c.Provenance
	if p == nil {
		return nil
	}
	for name, v := range map[string]string{"ref": p.Ref, "python": p.Python, "python_pkg": p.PythonPkg, "sqlite": p.SQLite, "root": p.Root, "snapshot": p.Snapshot, "host": p.Host, "driver": p.Driver} {
		if v == "" || len(v) > 200 || strings.ContainsAny(v, "/\\~") {
			return fmt.Errorf("provenance.%s must be a non-empty version or commit text without a path", name)
		}
	}
	want := RunsOf(c.Input.Zone)
	if len(p.Runs) != len(want) {
		return errors.New("provenance.runs must name the four runs")
	}
	for i, r := range p.Runs {
		if r != want[i] {
			return fmt.Errorf("provenance run %d is [%s, %d], the four-run rule gives [%s, %d] (5.3 point 4)", i+1, r.Zone, r.Seed, want[i].Zone, want[i].Seed)
		}
	}
	if s := p.Stale; s != nil && (!reDate.MatchString(s.Since) || !reSHA256.MatchString(s.PreviousPythonSHA256)) {
		return errors.New("provenance.stale needs a date and the previous SHA-256")
	}
	return nil
}

// checkWithheld: a value stored as {"sha256": ..., "withheld": <reason>} has exactly these keys,
// a SHA-256 and a reason (5.4, T-CASE-3).
func checkWithheld(v any, where string) error {
	switch t := v.(type) {
	case map[string]any:
		if _, ok := t["withheld"]; ok {
			return checkWithheldObject(t, where)
		}
		for k, x := range t {
			if err := checkWithheld(x, where+"."+k); err != nil {
				return err
			}
		}
	case []any:
		for i, x := range t {
			if err := checkWithheld(x, fmt.Sprintf("%s[%d]", where, i)); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkWithheldObject(obj map[string]any, where string) error {
	sum, _ := obj["sha256"].(string)
	reason, _ := obj["withheld"].(string)
	if len(obj) != 2 || !reSHA256.MatchString(sum) || strings.TrimSpace(reason) == "" {
		return fmt.Errorf("%s: a withheld value is {\"sha256\": <hash>, \"withheld\": <reason>}", where)
	}
	return nil
}
