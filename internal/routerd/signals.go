package routerd

import (
	"os"
	"os/signal"
	"syscall"
)

// signalBuffer is the room of the signal channel: the runtime drops a signal a full channel
// cannot take, and the loop reads one at a time.
const signalBuffer = 8

// Signals asks for the signals the daemon handles (brief 3.1 point 6): SIGTERM and SIGINT stop
// it, SIGHUP is logged, and SIGPIPE is taken so that a closed stdout or stderr pipe does not end
// the process (Go ends a program on a broken pipe on descriptor 1 or 2 unless the signal is
// notified). It must be called before the first line is written. stop gives the signals back.
func Signals() (ch <-chan os.Signal, stop func()) {
	c := make(chan os.Signal, signalBuffer)
	signal.Notify(c, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGPIPE)
	return c, func() { signal.Stop(c) }
}
