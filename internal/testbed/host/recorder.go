package host

import (
	"fmt"
	"runtime"
	"sync"
	"testing"
)

// Recorder is a testing.TB that records failures instead of failing the real test, so the test
// bed's own tests can prove that a guard fails a test. Run executes a function with it on a
// goroutine of its own: Fatal ends that goroutine only, and the recorder's cleanups run when the
// function has ended. TempDir, Setenv and Name are the real test's.
type Recorder struct {
	testing.TB
	mu       sync.Mutex
	errs     []string
	fatal    bool
	skipped  bool
	logs     []string
	cleanups []func()
}

// NewRecorder wraps the real test.
func NewRecorder(t testing.TB) *Recorder { return &Recorder{TB: t} }

// Run runs fn with the recorder and then the recorder's cleanups, last in first out.
func (r *Recorder) Run(fn func(testing.TB)) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn(r)
	}()
	<-done
	r.mu.Lock()
	cs := r.cleanups
	r.cleanups = nil
	r.mu.Unlock()
	for i := len(cs) - 1; i >= 0; i-- {
		r.runCleanup(cs[i])
	}
}

func (r *Recorder) runCleanup(f func()) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	<-done
}

// Cleanup registers f to run at the end of Run.
func (r *Recorder) Cleanup(f func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cleanups = append(r.cleanups, f)
}

// Helper does nothing.
func (r *Recorder) Helper() {}

// Errorf records a failure.
func (r *Recorder) Errorf(format string, args ...any) { r.record(fmt.Sprintf(format, args...)) }

// Error records a failure.
func (r *Recorder) Error(args ...any) { r.record(fmt.Sprint(args...)) }

// Fail records a failure without a message.
func (r *Recorder) Fail() { r.record("Fail") }

// FailNow records a failure and ends the running function.
func (r *Recorder) FailNow() {
	r.mu.Lock()
	r.fatal = true
	r.mu.Unlock()
	r.record("FailNow")
	runtime.Goexit()
}

// Fatalf records a failure and ends the running function.
func (r *Recorder) Fatalf(format string, args ...any) {
	r.mu.Lock()
	r.fatal = true
	r.mu.Unlock()
	r.record(fmt.Sprintf(format, args...))
	runtime.Goexit()
}

// Fatal records a failure and ends the running function.
func (r *Recorder) Fatal(args ...any) { r.Fatalf("%s", fmt.Sprint(args...)) }

// Logf records the message and passes it to the real test's log.
func (r *Recorder) Logf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	r.mu.Lock()
	r.logs = append(r.logs, msg)
	r.mu.Unlock()
	r.TB.Log(msg)
}

// Log records the message and passes it to the real test's log.
func (r *Recorder) Log(args ...any) { r.Logf("%s", fmt.Sprint(args...)) }

// Logs returns the recorded log and skip messages.
func (r *Recorder) Logs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.logs...)
}

// SkipNow records the skip and ends the running function (the real test is not skipped).
func (r *Recorder) SkipNow() {
	r.mu.Lock()
	r.skipped = true
	r.mu.Unlock()
	runtime.Goexit()
}

// Skip records the skip and ends the running function.
func (r *Recorder) Skip(args ...any) { r.Log(args...); r.SkipNow() }

// Skipf records the skip and ends the running function.
func (r *Recorder) Skipf(format string, args ...any) { r.Logf(format, args...); r.SkipNow() }

// Skipped reports whether the function skipped.
func (r *Recorder) Skipped() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.skipped
}

// Failed reports whether a failure was recorded.
func (r *Recorder) Failed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.errs) > 0
}

// Errors returns the recorded failure messages.
func (r *Recorder) Errors() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.errs...)
}

// WasFatal reports whether Fatal or FailNow was called.
func (r *Recorder) WasFatal() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fatal
}

func (r *Recorder) record(msg string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.errs = append(r.errs, msg)
}
