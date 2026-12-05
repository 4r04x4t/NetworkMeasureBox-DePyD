//go:build !router

// Package check is the add-on checker (brief P-09 5.2, addendum P-09s): the only code that reads
// an add-on file's bytes. It runs as `nmbd --addon-check`, started per connection by
// nmb-addon-check.socket (packaging/systemd): a throw-away process with no user of its own
// (DynamicUser), no network, no file it can open, CPU, memory, file size and run-time limits set
// by the unit, nmbd's own seccomp filter on, standard error on /dev/null.
//
// The request on standard input: one line "nmb-addon-check/1 <kind> <length>" and then exactly
// length bytes of the file (the caller cannot half-close the socket under nmbd's filter, so
// the length says where the file ends). The answer on standard output: the verdict of
// format.WriteVerdict. Exit 0 accepted, 1 refused, 2 the request was not valid.
package check

import (
	"bufio"
	"errors"
	"io"
	"strconv"
	"strings"

	"nmb/internal/addons/format"
)

// Exit codes.
const (
	ExitAccepted = 0
	ExitRefused  = 1
	ExitBad      = 2
)

const (
	requestHead = "nmb-addon-check/1"
	maxHeadLine = 64
)

// Request is the head line a caller sends before the file.
func Request(kind format.Kind, n int) []byte {
	return []byte(requestHead + " " + string(kind) + " " + strconv.Itoa(n) + "\n")
}

// readHead reads and checks the head line: a known kind and a length within its limit.
func readHead(r *bufio.Reader) (format.Kind, int, error) {
	var line []byte
	for len(line) <= maxHeadLine {
		c, err := r.ReadByte()
		if err != nil {
			return "", 0, err
		}
		if c == '\n' {
			parts := strings.Split(string(line), " ")
			if len(parts) != 3 || parts[0] != requestHead || !format.KnownKind(parts[1]) {
				return "", 0, errors.New("check: bad request head")
			}
			n, err := strconv.Atoi(parts[2])
			if err != nil || n < 0 || n > format.PackageLimit+1 || strconv.Itoa(n) != parts[2] {
				return "", 0, errors.New("check: bad length")
			}
			return format.Kind(parts[1]), n, nil
		}
		line = append(line, c)
	}
	return "", 0, errors.New("check: head too long")
}

// Run reads one request from in and writes the verdict to out.
func Run(in io.Reader, out io.Writer) int {
	r := bufio.NewReaderSize(in, maxHeadLine+format.PackageLimit+2)
	kind, n, err := readHead(r)
	if err != nil {
		return ExitBad
	}
	file := make([]byte, n)
	if _, err := io.ReadFull(r, file); err != nil {
		return ExitBad
	}
	res := format.CheckTheme(file)
	if _, err := out.Write(format.WriteVerdict(kind, &res)); err != nil {
		return ExitBad
	}
	if res.Accepted() {
		return ExitAccepted
	}
	return ExitRefused
}
