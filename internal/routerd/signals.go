package routerd

import (
	"os"
	"os/signal"
	"syscall"
)

const (
	// stopBuffer is the room of the stop channel. Only SIGTERM, SIGINT and SIGQUIT are sent to
	// it, so no other signal can fill it; one of them waiting is enough, and one that the
	// runtime drops because another already waits changes nothing.
	stopBuffer = 1
	// otherBuffer is the room of the channel of SIGHUP and SIGPIPE: the runtime drops a signal
	// a full channel cannot take, which loses nothing here (one is a counted line, the other
	// gets no line at all).
	otherBuffer = 8
)

// Signals asks for the signals the daemon handles (brief 3.1 point 6), on two channels so that
// a flood of the second kind can never cost a stop signal:
//
//	stop   SIGTERM, SIGINT and SIGQUIT stop the daemon cleanly. SIGQUIT is taken too, because
//	       the Go runtime would otherwise end the process with a dump of every goroutine on
//	       descriptor 2, past the scrubber.
//	other  SIGHUP is logged; SIGPIPE is taken so that a closed stdout or stderr pipe does not
//	       end the process (Go ends a program on a broken pipe on descriptor 1 or 2 unless the
//	       signal is notified).
//
// It must be called before the first line is written. release gives the signals back.
func Signals() (stop, other <-chan os.Signal, release func()) {
	s := make(chan os.Signal, stopBuffer)
	o := make(chan os.Signal, otherBuffer)
	signal.Notify(s, syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT)
	signal.Notify(o, syscall.SIGHUP, syscall.SIGPIPE)
	return s, o, func() {
		signal.Stop(s)
		signal.Stop(o)
	}
}
