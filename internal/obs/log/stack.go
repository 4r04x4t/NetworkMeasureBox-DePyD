package log

import (
	"runtime"
	"strconv"
	"strings"
)

// Stack limits (brief 3.1.4): at most 32 frames of the call site, function and file:line each.
const stackFrames = 32

// callerStack is the call-site stack of the logging call, skip frames above it: a Go error has
// no stack of its own (KF-0173, REQ-CL-0304). File names keep their last two elements, so no
// build machine's folder (with a user name in it) reaches a line.
func callerStack(skip int) string {
	pcs := make([]uintptr, stackFrames)
	n := runtime.Callers(skip+1, pcs)
	frames := runtime.CallersFrames(pcs[:n])
	var b strings.Builder
	for {
		f, more := frames.Next()
		if f.Function != "" {
			b.WriteString(f.Function)
			b.WriteByte(' ')
			b.WriteString(shortFile(f.File))
			b.WriteByte(':')
			b.WriteString(strconv.Itoa(f.Line))
			b.WriteByte('\n')
		}
		if !more {
			break
		}
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// callerSrc is file.go:line of the logging call (src, at trace and debug only).
func callerSrc(skip int) string {
	_, file, line, ok := runtime.Caller(skip + 1)
	if !ok {
		return ""
	}
	return shortFile(file) + ":" + strconv.Itoa(line)
}

// shortFile keeps the folder and the name of a source file.
func shortFile(file string) string {
	i := strings.LastIndexByte(file, '/')
	if i < 0 {
		return file
	}
	if j := strings.LastIndexByte(file[:i], '/'); j >= 0 {
		return file[j+1:]
	}
	return file
}
