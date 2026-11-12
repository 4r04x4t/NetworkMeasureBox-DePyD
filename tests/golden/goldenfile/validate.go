package goldenfile

import (
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
)

// Forms of the identifiers in a case file.
var (
	reGroup      = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	reCaseName   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,95}$`)
	rePackage    = regexp.MustCompile(`^[A-Z][0-9]?-[0-9]{2}[a-z]?$`)
	reReqID      = regexp.MustCompile(`^REQ-[A-Z]{2}-[0-9]{4}$`)
	reFaultID    = regexp.MustCompile(`^(KF-[0-9]{4}|F05-P[0-9]{1,2})$`)
	reKFID       = regexp.MustCompile(`^KF-[0-9]{4}$`)
	reSHA256     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	reCallName   = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,63}$`)
	reCommand    = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
	reTypeName   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]{0,127}$`)
	reErrKind    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	reInputPath  = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`)
	reAbsPlain   = regexp.MustCompile(`^/[A-Za-z0-9._/+-]{0,255}$`)
	reZone       = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]{0,31}(/[A-Za-z0-9_+-]{1,32}){0,2}$`)
	reModule     = regexp.MustCompile(`^[a-z_][a-z0-9_]*(\.[a-z_][a-z0-9_]*){0,7}$`)
	reConstant   = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,63}$`)
	reToolName   = regexp.MustCompile(`^[a-z0-9][a-z0-9._+-]{0,63}$`)
	reDate       = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
	reNaiveISO   = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}([T ][0-9]{2}:[0-9]{2}(:[0-9]{2}(\.[0-9]{1,6})?)?)?$`)
	reLevel      = regexp.MustCompile(`^(DEBUG|INFO|WARNING|ERROR|CRITICAL)$`)
	reSysconf    = regexp.MustCompile(`^SC_[A-Z0-9_]{1,40}$`)
	rePrintASCII = regexp.MustCompile(`^[ -~]{1,64}$`)
)

// Limits of an input (brief F-05 section 9).
const (
	maxFrames     = 4096
	maxFrameBytes = 64 << 10
	maxNoteLen    = 4000
	maxArgLen     = 1024
	maxCPUs       = 256
	maxID         = 65535
	maxPID        = 4194304
	caseFolder    = "/tmp/case/"
)

// AuditEvents returns the Python audit events the capture watches (5.3 point 5); a declared
// event must be one of them.
func AuditEvents() []string {
	return []string{
		"open", "os.listdir", "os.scandir", "os.walk", "os.fwalk", "glob.glob", "glob.glob/2",
		"pathlib.Path.glob", "pathlib.Path.rglob", "sqlite3.connect", "sqlite3.connect/handle",
		"sqlite3.enable_load_extension", "sqlite3.load_extension", "socket.connect", "socket.bind",
		"socket.sendto", "socket.sendmsg", "socket.getaddrinfo", "socket.gethostbyname",
		"socket.gethostbyaddr", "socket.getnameinfo", "socket.gethostname", "socket.sethostname",
		"os.kill", "http.client.connect", "urllib.Request", "smtplib.connect", "subprocess.Popen",
		"os.system", "os.exec", "os.posix_spawn", "os.spawn", "os.fork", "os.forkpty", "pty.spawn",
		"ctypes.dlopen", "os.mkdir", "os.remove", "os.rename", "os.rmdir", "os.chmod", "os.chown",
		"os.truncate", "os.utime", "os.symlink", "os.link", "shutil.chown", "shutil.copyfile",
		"shutil.move", "shutil.rmtree", "tempfile.mkstemp", "tempfile.mkdtemp",
	}
}

func (c *Case) checkForm() error {
	group, name, ok := strings.Cut(c.ID, "/")
	switch {
	case !ok || !reGroup.MatchString(group) || !reCaseName.MatchString(name):
		return errors.New("id must be <group>/<name>")
	case group != c.Group:
		return fmt.Errorf("id names group %q, the case says %q", group, c.Group)
	case !rePackage.MatchString(c.Owner):
		return fmt.Errorf("owner %q is not a package id", c.Owner)
	case c.Phase0 == nil:
		return errors.New("phase0 must be a list (empty when no Phase 0 row)")
	}
	for _, id := range c.Phase0 {
		if !reReqID.MatchString(id) {
			return fmt.Errorf("phase0 entry %q is not a requirement id", id)
		}
	}
	for k, v := range c.ErrorKinds {
		if !reTypeName.MatchString(k) || !reErrKind.MatchString(v) {
			return fmt.Errorf("error_kinds entry %q: %q is not a type name and an error kind", k, v)
		}
	}
	for _, check := range []func() error{c.Input.checkForm, c.checkPython, c.checkExpected, c.checkReview, c.checkProvenance} {
		if err := check(); err != nil {
			return err
		}
	}
	return nil
}

func (c *Case) checkPython() error {
	if c.Python == nil {
		if c.Provenance != nil {
			return errors.New("provenance without a python field")
		}
		return nil
	}
	if c.Input.Kind == KindExchange {
		return errors.New("an exchange case has no python field: its Python side is the recording in input.frames (brief 5.1, 5.5)")
	}
	if c.Provenance == nil {
		return errors.New("python field without provenance")
	}
	if c.Python.Run != nil {
		return c.Python.Run.checkForm()
	}
	for i, d := range c.Python.Differ {
		if len(d.Runs) == 0 {
			return fmt.Errorf("runs_differ[%d] names no run", i)
		}
		if err := d.Python.checkForm(); err != nil {
			return fmt.Errorf("runs_differ[%d]: %w", i, err)
		}
	}
	return nil
}

func (r *PythonRun) checkForm() error {
	if err := checkOutput(r.Encoding, r.Output, "python"); err != nil {
		return err
	}
	if r.Exception != nil && !reTypeName.MatchString(*r.Exception) {
		return fmt.Errorf("python.exception %q is not a type name", *r.Exception)
	}
	if r.Log == nil || r.Events == nil {
		return errors.New("python.log and python.events must be lists")
	}
	if err := checkLog(r.Log); err != nil {
		return err
	}
	for _, e := range r.Events {
		if err := e.checkForm(); err != nil {
			return err
		}
	}
	return checkFrames(r.Frames)
}

func (c *Case) checkExpected() error {
	e := c.Expected
	if e == nil {
		if c.Review.Verdict != VerdictOpen {
			return fmt.Errorf("verdict %q needs an expected field", c.Review.Verdict)
		}
		return nil
	}
	if err := checkHelpForm(&c.Input, e); err != nil {
		return err
	}
	if e.Encoding == EncProperties {
		if err := checkProperties(e.Output); err != nil {
			return err
		}
	} else if err := checkOutput(e.Encoding, e.Output, "expected"); err != nil {
		return err
	}
	if e.ErrorKind != nil && !reErrKind.MatchString(*e.ErrorKind) {
		return fmt.Errorf("expected.error_kind %q is not an error kind", *e.ErrorKind)
	}
	if err := checkLog(e.Log); err != nil {
		return err
	}
	return checkFrames(e.Frames)
}

// checkOutput checks that the output value matches its encoding.
func checkOutput(enc string, out any, field string) error {
	switch enc {
	case EncText:
		if _, ok := out.(string); !ok {
			return fmt.Errorf("%s.output must be a string for encoding utf-8", field)
		}
	case EncHex:
		s, ok := out.(string)
		if !ok || !isLowerHex(s) {
			return fmt.Errorf("%s.output must be lowercase hex for encoding hex", field)
		}
	case EncJSON:
	case EncNone:
		if out != nil {
			return fmt.Errorf("%s.output must be null for encoding none", field)
		}
	default:
		return fmt.Errorf("%s.encoding %q is not utf-8, hex, json or none", field, enc)
	}
	return checkWithheld(out, field+".output")
}

func checkLog(log []LogRecord) error {
	for _, r := range log {
		if !reLevel.MatchString(r.Level) {
			return fmt.Errorf("log level %q is not a logging level name", r.Level)
		}
	}
	return nil
}

func (e Event) checkForm() error {
	if !contains(AuditEvents(), e.Event) {
		return fmt.Errorf("event %q is not a watched audit event", e.Event)
	}
	if len(e.Arg) > maxArgLen || len(e.Value) > maxArgLen {
		return fmt.Errorf("event %q: argument or value longer than %d bytes", e.Event, maxArgLen)
	}
	switch e.Outcome {
	case "", "refused", "recorded":
		return nil
	}
	return fmt.Errorf("event %q: outcome %q is not refused or recorded", e.Event, e.Outcome)
}

func checkFrames(frames []RawFrame) error {
	if len(frames) > maxFrames {
		return fmt.Errorf("%d frames, more than %d", len(frames), maxFrames)
	}
	for i, f := range frames {
		if err := f.checkForm(); err != nil {
			return fmt.Errorf("frame %d: %w", i+1, err)
		}
	}
	return nil
}

func (f RawFrame) checkForm() error {
	if f.Dir != DirToBox && f.Dir != DirFromBox {
		return fmt.Errorf("dir %q is not to_box or from_box", f.Dir)
	}
	if !isLowerHex(f.Data) || len(f.Data)/2 > maxFrameBytes {
		return fmt.Errorf("data must be lowercase hex of at most %d bytes", maxFrameBytes)
	}
	if len(f.Note) > maxNoteLen {
		return errors.New("note too long")
	}
	n := len(f.Data) / 2
	for _, s := range f.LengthOnly {
		if !s.inside(n) || strings.TrimSpace(s.Reason) == "" || len(s.Reason) > maxNoteLen {
			return fmt.Errorf("length-only field %d+%d must lie inside the frame and carry a reason", s.Offset, s.Length)
		}
	}
	return nil
}

func isLowerHex(s string) bool {
	if len(s)%2 != 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func decodeHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		return nil
	}
	return b
}

// checkInputPath: a path relative to tests/golden/inputs/, clean, inside it (no "..", not
// absolute); symbolic links are refused by the suite, which sees the folder.
func checkInputPath(field, p string) error {
	if p == "" {
		return nil
	}
	if !reInputPath.MatchString(p) || path.Clean(p) != p || strings.HasPrefix(p, "../") || p == ".." || strings.Contains(p, "/../") {
		return fmt.Errorf("%s %q must be a clean relative path inside tests/golden/inputs/", field, p)
	}
	for _, part := range strings.Split(p, "/") {
		if part == "." || part == ".." {
			return fmt.Errorf("%s %q must not contain . or .. parts", field, p)
		}
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
