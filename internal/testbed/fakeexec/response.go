package fakeexec

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"strings"
	"time"

	"nmb/platform"
)

// Behaviours a recorded answer can have besides a normal exit.
const (
	BehaviourNormal        = ""
	BehaviourHang          = "hang"           // runs until the deadline: timeout
	BehaviourKilled        = "killed"         // ended by a signal
	BehaviourNotExecutable = "not-executable" // the file is there but cannot be run
	BehaviourStarted       = "started"        // recorded as a start of a long-running child
)

// Response is one recorded answer. Source names the record and command it was captured from
// ("I-01 section 7, guest nft --version"); an answer without one is refused (REQ-CT-0013: a fake
// returns what the real tool returned, and says where that was seen). DurationMs is set only when
// the record measured the run (absent, never 0, when it did not). Output that is not UTF-8 is
// kept byte for byte in StdoutBase64 or StderrBase64 (standard base64) instead of Stdout or
// Stderr, which JSON strings cannot hold exactly.
type Response struct {
	Source       string          `json:"source"`
	Tool         platform.ToolID `json:"tool"`
	Args         []string        `json:"args"`
	Exit         int             `json:"exit"`
	DurationMs   *int64          `json:"duration_ms,omitempty"`
	Stdout       string          `json:"stdout"`
	Stderr       string          `json:"stderr"`
	StdoutBase64 string          `json:"stdout_base64,omitempty"`
	StderrBase64 string          `json:"stderr_base64,omitempty"`
	Behaviour    string          `json:"behaviour,omitempty"`
}

// output is one stream of the answer as bytes: the base64 form when it is set.
func output(text, b64 string) ([]byte, error) {
	if b64 == "" {
		return []byte(text), nil
	}
	if text != "" {
		return nil, fmt.Errorf("a stream is given both as text and as base64")
	}
	return base64.StdEncoding.Strict().DecodeString(b64)
}

// Streams returns stdout and stderr as the tool wrote them.
func (r Response) Streams() (stdout, stderr []byte, err error) {
	if stdout, err = output(r.Stdout, r.StdoutBase64); err != nil {
		return nil, nil, err
	}
	stderr, err = output(r.Stderr, r.StderrBase64)
	return stdout, stderr, err
}

// duration is the recorded duration; a fake answer takes no time on the fake clock, so an answer
// whose record did not measure the run reports zero elapsed time, which is what the fake took.
func (r Response) duration() time.Duration {
	if r.DurationMs == nil {
		return 0
	}
	return time.Duration(*r.DurationMs) * time.Millisecond
}

// Limits of a response file.
const (
	maxResponseFile = 1 << 20
	maxArgs         = 256
	maxArgLen       = 4096
)

const toolIDPattern = `^[a-z0-9][a-z0-9_.-]{0,63}$`

func (r Response) validate() error {
	if strings.TrimSpace(r.Source) == "" {
		return fmt.Errorf("answer for %s %q has no source", r.Tool, r.Args)
	}
	if !regexp.MustCompile(toolIDPattern).MatchString(string(r.Tool)) {
		return fmt.Errorf("tool id %q is not of the form %s", r.Tool, toolIDPattern)
	}
	if len(r.Args) > maxArgs {
		return fmt.Errorf("answer for %s: %d arguments, at most %d", r.Tool, len(r.Args), maxArgs)
	}
	for _, a := range r.Args {
		if len(a) > maxArgLen || strings.ContainsRune(a, 0) {
			return fmt.Errorf("answer for %s: an argument is too long or holds NUL", r.Tool)
		}
	}
	if r.Exit < 0 || r.Exit > 255 || (r.DurationMs != nil && *r.DurationMs < 0) {
		return fmt.Errorf("answer for %s: exit %d or duration out of range", r.Tool, r.Exit)
	}
	if _, _, err := r.Streams(); err != nil {
		return fmt.Errorf("answer for %s: %w", r.Tool, err)
	}
	switch r.Behaviour {
	case BehaviourNormal, BehaviourHang, BehaviourKilled, BehaviourNotExecutable, BehaviourStarted:
		return nil
	}
	return fmt.Errorf("answer for %s: unknown behaviour %q", r.Tool, r.Behaviour)
}

// Parse reads one response file: one JSON object, unknown fields refused, at most 1 MiB.
func Parse(r io.Reader) (Response, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxResponseFile+1))
	if err != nil {
		return Response{}, fmt.Errorf("fakeexec: reading a response: %w", err)
	}
	if len(data) > maxResponseFile {
		return Response{}, fmt.Errorf("fakeexec: a response file is over %d bytes", maxResponseFile)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var resp Response
	if err := dec.Decode(&resp); err != nil {
		return Response{}, fmt.Errorf("fakeexec: %w", err)
	}
	if dec.More() {
		return Response{}, fmt.Errorf("fakeexec: more than one object in a response file")
	}
	if err := resp.validate(); err != nil {
		return Response{}, fmt.Errorf("fakeexec: %w", err)
	}
	return resp, nil
}

// LoadDir reads every *.json response of one folder of fsys (testdata, embedded files).
func LoadDir(fsys fs.FS, dir string) ([]Response, error) {
	names, err := fs.Glob(fsys, path.Join(dir, "*.json"))
	if err != nil {
		return nil, fmt.Errorf("fakeexec: %w", err)
	}
	var out []Response
	for _, n := range names {
		f, err := fsys.Open(n)
		if err != nil {
			return nil, fmt.Errorf("fakeexec: %w", err)
		}
		resp, perr := Parse(f)
		_ = f.Close()
		if perr != nil {
			return nil, fmt.Errorf("%s: %w", n, perr)
		}
		out = append(out, resp)
	}
	return out, nil
}
