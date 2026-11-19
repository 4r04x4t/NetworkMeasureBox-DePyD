package main

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// qemu-user's -strace writes "PID name(args) = result"; lines of two threads can run into each
// other ("PID a(x)PID b(y) = 0"), and calls qemu does not know appear as "PID Unknown syscall N"
// or similar. traceNames returns the call names after the first seccomp call (start-up calls of
// the runtime before main are not filtered and must not widen the list, brief 5.3) and whether a
// seccomp call was seen at all. Numbers of unknown calls are mapped through sysnum.
func traceNames(r io.Reader, sysnum map[string]uint32) (names map[string]bool, sawSeccomp bool, err error) {
	byNr := map[uint32]string{}
	for n, nr := range sysnum {
		byNr[nr] = n
	}
	names = map[string]bool{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		for _, c := range callsInLine(sc.Text()) {
			if c.unknown != "" {
				nr, perr := strconv.ParseUint(c.unknown, 10, 32)
				name, ok := byNr[uint32(nr)]
				if perr != nil || !ok {
					return nil, false, fmt.Errorf("trace names call number %q that has no name", c.unknown)
				}
				c.name = name
			}
			if !sawSeccomp {
				sawSeccomp = c.name == "seccomp"
				continue
			}
			names[c.name] = true
		}
	}
	return names, sawSeccomp, sc.Err()
}

type call struct{ name, unknown string }

const unknownWord = "Unknown syscall "

// callsInLine finds every "PID name(" and "PID Unknown syscall N" in one line.
func callsInLine(line string) []call {
	var out []call
	for i := 0; i < len(line); {
		j := i
		for j < len(line) && line[j] >= '0' && line[j] <= '9' {
			j++
		}
		if j == i || j >= len(line) || line[j] != ' ' || (i > 0 && isWord(line[i-1])) {
			i = maxInt(j, i+1)
			continue
		}
		rest := line[j+1:]
		if strings.HasPrefix(rest, unknownWord) {
			k := len(unknownWord)
			for k < len(rest) && rest[k] >= '0' && rest[k] <= '9' {
				k++
			}
			if k > len(unknownWord) {
				out = append(out, call{unknown: rest[len(unknownWord):k]})
			}
			i = j + 1 + k
			continue
		}
		k := 0
		for k < len(rest) && isWord(rest[k]) {
			k++
		}
		if k > 0 && k < len(rest) && rest[k] == '(' && validName(rest[:k]) {
			out = append(out, call{name: rest[:k]})
		}
		i = j + 1 + k
	}
	return out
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
