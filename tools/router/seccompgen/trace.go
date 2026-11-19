package main

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// qemu-user's -strace writes "PID name(args) = result"; lines of two threads can run into each
// other ("PID a(x)PID b(y) = 0"), and calls qemu does not know appear as "PID Unknown syscall N".
// traceNames returns the call names after the first seccomp call (start-up calls of the runtime
// before main are not filtered and must not widen the list, brief 5.3) and whether a seccomp
// call was seen at all. Numbers of unknown calls are mapped through sysnum.
func traceNames(r io.Reader, sysnum map[string]uint32) (names map[string]bool, sawSeccomp bool, err error) {
	byNr := map[string]string{}
	for n, nr := range sysnum {
		byNr[strconv.FormatUint(uint64(nr), 10)] = n
	}
	names = map[string]bool{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		for _, c := range callsInLine(sc.Text()) {
			name, err := c.resolve(byNr)
			if err != nil {
				return nil, false, err
			}
			if sawSeccomp {
				names[name] = true
			}
			sawSeccomp = sawSeccomp || name == "seccomp"
		}
	}
	return names, sawSeccomp, sc.Err()
}

type call struct{ name, unknown string }

func (c call) resolve(byNr map[string]string) (string, error) {
	if c.unknown == "" {
		return c.name, nil
	}
	if n, ok := byNr[c.unknown]; ok {
		return n, nil
	}
	return "", fmt.Errorf("trace names call number %q that has no name", c.unknown)
}

const unknownWord = "Unknown syscall "

// callsInLine finds every "PID name(" and "PID Unknown syscall N" in one line. A PID is a run
// of digits not preceded by a word character and followed by one space.
func callsInLine(line string) []call {
	var out []call
	for i := 0; i < len(line); {
		j := skipDigits(line, i)
		if j == i || j >= len(line) || line[j] != ' ' || (i > 0 && isWord(line[i-1])) {
			i = maxInt(j, i+1)
			continue
		}
		c, used := callAfterPID(line[j+1:])
		if c != (call{}) {
			out = append(out, c)
		}
		i = j + 1 + used
	}
	return out
}

// callAfterPID reads one call at the start of rest and how many bytes it looked at.
func callAfterPID(rest string) (call, int) {
	if strings.HasPrefix(rest, unknownWord) {
		k := skipDigits(rest, len(unknownWord))
		if k == len(unknownWord) {
			return call{}, k
		}
		return call{unknown: rest[len(unknownWord):k]}, k
	}
	k := 0
	for k < len(rest) && isWord(rest[k]) {
		k++
	}
	if k > 0 && k < len(rest) && rest[k] == '(' && validName(rest[:k]) {
		return call{name: rest[:k]}, k
	}
	return call{}, k
}

func skipDigits(s string, i int) int {
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return i
}

func isWord(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c >= 'A' && c <= 'Z'
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
