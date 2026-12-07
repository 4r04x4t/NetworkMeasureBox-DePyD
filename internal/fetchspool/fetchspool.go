// Package fetchspool is nmbd's side of the router's HTTPS broker (package RTHTTPS step 2,
// /usr/libexec/nmb-fetch). nmbd links no TLS and its seccomp filter refuses execve, so it never
// starts uclient-fetch itself: it writes a request into the broker's spool, wakes the broker
// through the spool's FIFO and waits for the status file. The request is checked here by the
// broker's own rules too (method, host characters, path characters, size), so a bad request is
// refused before anything is written. A token or password goes only into Request.Body, which
// the broker hands to uclient-fetch as a 0600 file, never on a command line; the URL must carry
// no secret.
package fetchspool

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"nmb/internal/statefile/kernrand"
)

// Limits of the broker (nmb-fetch NMAX, PMAX; hosts as in RFC 1035).
const (
	MaxAnswer = 1 << 20
	// MaxCount is the most bytes of a counted download (nmb-fetch CMAX).
	MaxCount = 200 << 20
	// countAnswerMax: "b=N\nt0=N\nt1=N\n".
	countAnswerMax = 64
	maxPath        = 1024
	maxHost        = 253
	// DefaultDir is the spool the init script /etc/init.d/nmb-fetch makes.
	DefaultDir = "/tmp/nmb-fetch"
	// statusMax: "rc=NNN\n".
	statusMax = 16
)

// Status codes of the broker beyond uclient-fetch's own 1-99.
const (
	codeRefused = 100
	codeCut     = 101
	codeLate    = 102
	codeStopped = 103
	codeMemory  = 104
)

// stopGrace is how long Do waits for the broker to see a stop file before the request's files
// are removed (the broker looks once a second).
const stopGrace = 3 * time.Second

// Errors of Do.
var (
	ErrRequest = errors.New("fetchspool: request refused before sending")
	ErrRefused = errors.New("fetchspool: the broker refused the request")
	ErrCut     = errors.New("fetchspool: the answer was longer than the limit")
	ErrLate    = errors.New("fetchspool: the broker's time cap ended the fetch")
	ErrFetch   = errors.New("fetchspool: uclient-fetch failed")
	ErrNoAns   = errors.New("fetchspool: no status from the broker in time")
	ErrStopped = errors.New("fetchspool: the broker stopped the fetch on request")
	ErrMemory  = errors.New("fetchspool: the broker refused or stopped the fetch, memory low")
)

// Request is one HTTPS request: GET when Body is nil, POST otherwise.
type Request struct {
	Host string
	Path string
	Body []byte
	// Max is the largest answer taken, 1..MaxAnswer bytes (1..MaxCount when counted).
	Max int
	// count: the broker counts and drops the answer (Client.Count).
	count bool
}

// Counted is a counted download: the bytes and the broker's /proc/uptime times around it
// (centiseconds; the time includes the TLS handshake, so the rate is of lower precision).
type Counted struct {
	Bytes  int64
	Centis int64
}

// Count downloads https://host+path through the broker in count mode: at most max bytes are
// read, counted and dropped by the broker; none reach nmbd or a file.
func (c Client) Count(ctx context.Context, host, path string, limit int) (Counted, error) {
	b, err := c.Do(ctx, Request{Host: host, Path: path, Max: limit, count: true})
	if err != nil {
		return Counted{}, err
	}
	return parseCounted(b)
}

// parseCounted reads the three lines b=, t0=, t1= of a count answer.
func parseCounted(b []byte) (Counted, error) {
	var v [3]int64
	keys := [3]string{"b=", "t0=", "t1="}
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if len(lines) != 3 {
		return Counted{}, ErrFetch
	}
	for i, l := range lines {
		num, ok := strings.CutPrefix(l, keys[i])
		n, err := strconv.ParseInt(num, 10, 64)
		if !ok || err != nil || n < 0 {
			return Counted{}, ErrFetch
		}
		v[i] = n
	}
	if v[2] < v[1] {
		return Counted{}, ErrFetch
	}
	return Counted{Bytes: v[0], Centis: v[2] - v[1]}, nil
}

// Client writes requests into the spool Dir.
type Client struct {
	Dir string
	// Poll is the time between two looks for the status (0: 200 ms).
	Poll time.Duration
}

// Do sends r and waits for the broker's status until ctx ends. The spool files of the request
// are removed on every way out.
func (c Client) Do(ctx context.Context, r Request) ([]byte, error) {
	if err := check(r); err != nil {
		return nil, err
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	paths := c.paths(id)
	defer paths.remove()
	if err := c.write(paths, r); err != nil {
		return nil, err
	}
	if err := c.wake(id); err != nil {
		return nil, err
	}
	code, err := c.await(ctx, paths.status)
	if err != nil {
		c.stop(paths)
		return nil, err
	}
	ansMax := r.Max
	if r.count {
		ansMax = countAnswerMax
	}
	return readAnswer(paths.answer, ansMax, code)
}

// check applies the broker's rules (nmb-fetch host_ok without the list, path_ok, n).
func check(r Request) error {
	limit := MaxAnswer
	if r.count {
		limit = MaxCount
		if r.Body != nil {
			return fmt.Errorf("%w: a counted request is a GET", ErrRequest)
		}
	}
	if r.Max < 1 || r.Max > limit {
		return fmt.Errorf("%w: answer limit %d", ErrRequest, r.Max)
	}
	if !hostChars(r.Host) {
		return fmt.Errorf("%w: host", ErrRequest)
	}
	if !pathChars(r.Path) {
		return fmt.Errorf("%w: path", ErrRequest)
	}
	return nil
}

func hostChars(h string) bool {
	if h == "" || len(h) > maxHost || h[0] == '.' || h[len(h)-1] == '.' || strings.Contains(h, "..") {
		return false
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '-') {
			return false
		}
	}
	return true
}

func pathChars(p string) bool {
	if p == "" || p[0] != '/' || len(p) > maxPath {
		return false
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !alnum && !strings.ContainsRune("._~/?&=%+-", rune(c)) {
			return false
		}
	}
	return true
}

// newID is 16 lower-case hex digits from the kernel's random source.
func newID() (string, error) {
	var b [8]byte
	if err := kernrand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

type spoolPaths struct {
	req, reqTmp, body, stop, answer, status string
}

func (c Client) paths(id string) spoolPaths {
	dir := c.dir()
	return spoolPaths{
		req:    filepath.Join(dir, "req", id),
		reqTmp: filepath.Join(dir, "req", id+".tmp"),
		body:   filepath.Join(dir, "req", id+".b"),
		stop:   filepath.Join(dir, "req", id+".stop"),
		answer: filepath.Join(dir, "out", id),
		status: filepath.Join(dir, "out", id+".st"),
	}
}

func (p spoolPaths) remove() {
	for _, f := range []string{p.req, p.reqTmp, p.body, p.stop, p.answer, p.status} {
		_ = os.Remove(f) // a file the broker already removed is fine
	}
}

func (c Client) dir() string {
	if c.Dir == "" {
		return DefaultDir
	}
	return c.Dir
}

// write makes the body file (POST) and then the request file, which appears whole by rename.
func (c Client) write(p spoolPaths, r Request) error {
	method := "GET"
	if r.Body != nil {
		method = "POST"
		if err := writeNew(p.body, r.Body); err != nil {
			return err
		}
	}
	text := "m=" + method + "\nh=" + r.Host + "\np=" + r.Path + "\nn=" + strconv.Itoa(r.Max) + "\n"
	if r.count {
		text += "d=1\n"
	}
	if err := writeNew(p.reqTmp, []byte(text)); err != nil {
		return err
	}
	return os.Rename(p.reqTmp, p.req)
}

// writeNew creates name 0600, never through a link or over an old file.
func writeNew(name string, b []byte) error {
	f, err := os.OpenFile(filepath.Clean(name), os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close() // the write error is the one reported
		return err
	}
	return f.Close()
}

// wake writes the id to the FIFO without blocking: no reader (broker down) is an error.
func (c Client) wake(id string) error {
	f, err := os.OpenFile(filepath.Join(c.dir(), "wake"), os.O_WRONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("fetchspool: broker not reachable: %w", err)
	}
	_, err = f.Write([]byte(id + "\n"))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// stop asks the broker to end a fetch nobody waits for any more (RTFIX1: a guard's cancel or a
// run's end left it fetching up to the broker's time cap) and waits up to stopGrace for its
// status, so the stop file is not removed before the broker saw it.
func (c Client) stop(p spoolPaths) {
	if writeNew(p.stop, nil) != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), stopGrace)
	defer cancel()
	_, _ = c.await(ctx, p.status) // only the wait matters
}

// await polls for the status file until ctx ends and returns its code.
func (c Client) await(ctx context.Context, status string) (int, error) {
	poll := c.Poll
	if poll <= 0 {
		poll = 200 * time.Millisecond
	}
	t := time.NewTicker(poll)
	defer t.Stop()
	for {
		if code, ok := readStatus(status); ok {
			return code, nil
		}
		select {
		case <-ctx.Done():
			return 0, ErrNoAns
		case <-t.C:
		}
	}
}

func readStatus(name string) (int, bool) {
	b, err := readMost(name, statusMax)
	if err != nil {
		return 0, false
	}
	s := strings.TrimSuffix(string(b), "\n")
	if !strings.HasPrefix(s, "rc=") {
		return 0, false
	}
	n, err := strconv.Atoi(s[3:])
	if err != nil || n < 0 || n > 999 {
		return 0, false
	}
	return n, true
}

func readAnswer(name string, max, code int) ([]byte, error) {
	switch {
	case code == codeRefused:
		return nil, ErrRefused
	case code == codeCut:
		return nil, ErrCut
	case code == codeLate:
		return nil, ErrLate
	case code == codeStopped:
		return nil, ErrStopped
	case code == codeMemory:
		return nil, ErrMemory
	case code != 0:
		return nil, fmt.Errorf("%w: code %d", ErrFetch, code)
	}
	return readMost(name, max)
}

// readMost reads at most max bytes of name, never through a link. The buffer is sized from the
// file once (RTFIX1: io.ReadAll grew it step by step, about twice a 130 KB answer at its peak).
func readMost(name string, max int) ([]byte, error) {
	f, err := os.OpenFile(filepath.Clean(name), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() // read-only
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	b := make([]byte, min(st.Size(), int64(max)))
	n, err := io.ReadFull(f, b)
	if errors.Is(err, io.ErrUnexpectedEOF) {
		err = nil // the file was shorter than its size said: what is there is the answer
	}
	return b[:n], err
}
