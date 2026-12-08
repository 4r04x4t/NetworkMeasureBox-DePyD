// Package rcfgspool is nmbd's side of the router's settings helper (package RTUI3,
// /usr/libexec/nmb-rcfg, run by root). nmbd runs as user nmb in ujail and cannot run uci: it
// writes one request (an action and its fields) into the helper's spool, wakes the helper through
// the spool's FIFO and waits for the status file, as internal/fetchspool does for the HTTPS
// broker. The helper checks every field again by its own rules: this side only refuses what can
// never be a field (an unknown action, a name that is not lower-case letters, a value with a
// control character or longer than MaxValue), so nothing it writes can add a line to the request.
// A Wi-Fi key or PPPoE password is only in the request file (0600, nmb's folder), which the
// helper deletes when it has read it, and which is deleted here on every way out as well.
package rcfgspool

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"nmb/internal/statefile/kernrand"
)

const (
	// DefaultDir is the spool the init script /etc/init.d/nmb-rcfg makes.
	DefaultDir = "/tmp/nmb-rcfg"
	// MaxValue is the longest field value: the usign signature line of a firmware image (100
	// base64 characters, RTUI2); a WPA key is at most 64 (the helper checks each field's own length).
	MaxValue = 100
	// maxAnswer bounds the answer read (the show action: settings, 64 leases, 40 log lines).
	maxAnswer = 16 << 10
	statusMax = 16
)

// The helper's status codes.
const (
	CodeDone    = 0
	CodeInvalid = 1
	CodeBusy    = 2
	CodeBad     = 3
	CodeFailed  = 4
)

// Errors of Ask.
var (
	ErrRequest = errors.New("rcfgspool: request refused before sending")
	ErrNoAns   = errors.New("rcfgspool: no status from the helper in time")
)

// Actions are the helper's actions.
var Actions = []string{"show", "wifi", "guest", "wan", "lan", "system", "confirm", "reboot",
	// the firmware update and factory reset (RTUI2, nmb-rcfg-fw; internal/sysop asks them)
	"fw_prepare", "fw_flash", "fw_cancel", "factory", "fw_status"}

// Field is one field of a request.
type Field struct{ Name, Value string }

// Answer is the helper's status code and its answer lines (KEY=VALUE); ID is the request's id.
type Answer struct {
	ID    string
	Code  int
	Lines []string
}

// Client writes requests into the spool Dir.
type Client struct {
	Dir string
	// Poll is the time between two looks for the status (0: 200 ms).
	Poll time.Duration
}

// Ask sends one action and waits for the helper's status until ctx ends.
func (c Client) Ask(ctx context.Context, action string, fields []Field) (Answer, error) {
	text, ok := requestText(action, fields)
	if !ok {
		return Answer{}, ErrRequest
	}
	var raw [8]byte
	if err := kernrand.Read(raw[:]); err != nil {
		return Answer{}, err
	}
	id := hex.EncodeToString(raw[:])
	dir := c.Dir
	if dir == "" {
		dir = DefaultDir
	}
	req := filepath.Join(dir, "req", id)
	defer func() { _ = os.Remove(req) }() // the helper removes it first; a gone file is fine
	err := writeNew(req+".tmp", text)
	clear(text)
	if err == nil {
		err = os.Rename(req+".tmp", req)
	}
	_ = os.Remove(req + ".tmp") // gone after the rename
	if err == nil {
		err = wake(filepath.Join(dir, "wake"), id)
	}
	if err != nil {
		return Answer{}, err
	}
	code, err := c.await(ctx, filepath.Join(dir, "out", id+".st"))
	if err != nil {
		return Answer{}, err
	}
	b, err := readMost(filepath.Join(dir, "out", id), maxAnswer)
	if err != nil {
		return Answer{}, err
	}
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if len(b) == 0 {
		lines = nil
	}
	return Answer{ID: id, Code: code, Lines: lines}, nil
}

// requestText is the request file: "a=ACTION" and one NAME=VALUE line per field.
func requestText(action string, fields []Field) ([]byte, bool) {
	known := false
	for _, a := range Actions {
		known = known || a == action
	}
	if !known {
		return nil, false
	}
	b := []byte("a=" + action + "\n")
	for _, f := range fields {
		if !nameOK(f.Name) || !valueOK(f.Value) {
			clear(b)
			return nil, false
		}
		b = append(append(append(append(b, f.Name...), '='), f.Value...), '\n')
	}
	return b, true
}

func nameOK(n string) bool {
	if n == "" || len(n) > 16 || n == "a" {
		return false
	}
	for i := 0; i < len(n); i++ {
		if n[i] < 'a' || n[i] > 'z' {
			return false
		}
	}
	return true
}

// valueOK: printable ASCII only (the helper's own rule), at most MaxValue bytes.
func valueOK(v string) bool {
	if len(v) > MaxValue {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x20 || v[i] > 0x7e {
			return false
		}
	}
	return true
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

// wake writes the id to the FIFO without blocking: no reader (helper down) is an error.
func wake(fifo, id string) error {
	f, err := os.OpenFile(filepath.Clean(fifo), os.O_WRONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	_, err = f.Write([]byte(id + "\n"))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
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
		if b, err := readMost(status, statusMax); err == nil {
			s, ok := strings.CutPrefix(strings.TrimSuffix(string(b), "\n"), "rc=")
			if n, err := strconv.Atoi(s); ok && err == nil && n >= 0 && n <= CodeFailed {
				return n, nil
			}
		}
		select {
		case <-ctx.Done():
			return 0, ErrNoAns
		case <-t.C:
		}
	}
}

// readMost reads at most max bytes of name, never through a link.
func readMost(name string, max int) ([]byte, error) {
	f, err := os.OpenFile(filepath.Clean(name), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() // read-only
	return io.ReadAll(io.LimitReader(f, int64(max)))
}
