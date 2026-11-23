// Package proto is the wire format of the iPerf3 control protocol (brief M-09 3.1), with no
// I/O beyond io.Reader and io.Writer: the state bytes, the 37-byte cookie, the framed JSON
// objects (a 4-byte big-endian length, then the JSON), the client's parameters, both sides'
// results and the server's error report. iPerf3 has no RFC; the facts are the interface of
// esnet/iperf (3.16 to 3.22, brief M-09 S-01 and S-04): constants and member names needed to
// interoperate, no upstream code. Every integer on the wire is big-endian through
// encoding/binary, so the same bytes are read on the big-endian MIPS router.
package proto

import (
	"fmt"
	"io"
)

// State is one signed state byte of the control connection (iperf_api.h).
type State int8

// The states. 3 and 5-8 are not used by upstream; any other value is a protocol error.
const (
	TestStart       State = 1
	TestRunning     State = 2
	TestEnd         State = 4
	ParamExchange   State = 9
	CreateStreams   State = 10
	ServerTerminate State = 11
	ClientTerminate State = 12
	ExchangeResults State = 13
	DisplayResults  State = 14
	IperfStart      State = 15
	IperfDone       State = 16
	AccessDenied    State = -1
	ServerError     State = -2
)

// Known reports whether s is one of the states above.
func (s State) Known() bool {
	switch s {
	case TestStart, TestRunning, TestEnd, ParamExchange, CreateStreams, ServerTerminate,
		ClientTerminate, ExchangeResults, DisplayResults, IperfStart, IperfDone, AccessDenied, ServerError:
		return true
	}
	return false
}

// Byte is the state as it goes on the wire.
func (s State) Byte() byte { return byte(s) } // #nosec G115 -- a signed byte on the wire, by definition

// StateOf reads a state byte.
func StateOf(b byte) State { return State(int8(b)) } // #nosec G115 -- the wire byte is signed

// String names a state for records (never shown to people).
func (s State) String() string {
	if n, ok := stateNames()[s]; ok {
		return n
	}
	return fmt.Sprintf("state(%d)", int8(s))
}

func stateNames() map[State]string {
	return map[State]string{TestStart: "TEST_START", TestRunning: "TEST_RUNNING", TestEnd: "TEST_END",
		ParamExchange: "PARAM_EXCHANGE", CreateStreams: "CREATE_STREAMS", ServerTerminate: "SERVER_TERMINATE",
		ClientTerminate: "CLIENT_TERMINATE", ExchangeResults: "EXCHANGE_RESULTS", DisplayResults: "DISPLAY_RESULTS",
		IperfStart: "IPERF_START", IperfDone: "IPERF_DONE", AccessDenied: "ACCESS_DENIED", ServerError: "SERVER_ERROR"}
}

// ReadState reads one state byte. An unknown value is an error.
func ReadState(r io.Reader) (State, error) {
	var b [1]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return 0, err
	}
	s := StateOf(b[0])
	if !s.Known() {
		return s, fmt.Errorf("%w: state byte 0x%02x", ErrProtocol, b[0])
	}
	return s, nil
}

// WriteState writes one state byte.
func WriteState(w io.Writer, s State) error {
	_, err := w.Write([]byte{s.Byte()})
	return err
}

// DefaultPort is iPerf3's port (iperf.h).
const DefaultPort = 5201

// Error numbers of the server that the client classifies (iperf_api.h; brief M-09 3.6).
const (
	ErrTotalRate          int32 = 27  // IETOTALRATE: above the server's --server-bitrate-limit
	ErrMaxDuration        int32 = 37  // IEMAXSERVERTESTDURATIONEXCEEDED (3.20 and later)
	ErrAccessDeniedNumber int32 = 121 // IEACCESSDENIED: the text of a busy server
	ErrAuthTest           int32 = 142 // IEAUTHTEST (sent by 3.16-3.20)
	ErrTestDurationExpire int32 = 160 // IESERVERTESTDURATIONEXPIRED: the server's guard timer
)

// IsPolicyRefusal reports whether a SERVER_ERROR number is the operator's own refusal: the
// total rate limit, the duration limit, or a failed authentication.
func IsPolicyRefusal(n int32) bool {
	return n == ErrTotalRate || n == ErrMaxDuration || n == ErrAuthTest
}
