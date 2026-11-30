// Package log stands in for nmb/internal/obs/log in loglint's test module (parsed, never built).
package log

// Logger is the stand-in.
type Logger struct{}

// Field is the stand-in.
type Field struct{}

// Str is the stand-in.
func Str(k, v string) Field { return Field{} }

// Int is the stand-in.
func Int(k string, v int64) Field { return Field{} }

// Info is the stand-in.
func (l *Logger) Info(event, msg string, fs ...Field) {}

// Error is the stand-in.
func (l *Logger) Error(event, msg string, err error, fs ...Field) {}

// EventShared is an event code of the log package.
const EventShared = "shared_event"
