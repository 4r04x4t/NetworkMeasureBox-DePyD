// Package ipc is the local IPC between the processes of the box (F-04c 3.10 at 11f8cd9; brief
// C-03 3.11.3): one Unix stream socket per component, RUN/<comp>/ctl.sock, one JSON object per
// line, the peer's uid from SO_PEERCRED checked against each verb's callers, and the client's
// check of the server's uid before it sends a frame.
//
// Limits are fixed before anything is parsed: the read limit of a connection is set when the
// peer is known (the largest max_frame among the verbs that peer may call, else 64 KiB;
// O-F04-352), a frame over it is answered "invalid" without parsing, and after the verb is known
// a frame over that verb's limit is refused the same way (O-F04-365). Connections, connections
// per uid and streams per uid are capped; an idle connection is closed; a stream whose client
// does not read is dropped. Every error answer is the API's one error body with the key
// ipc.error.<code> (O-F04-293).
package ipc

import "time"

// Limits of F-04c 3.10.1 and 3.12 and of brief 3.11.3.
const (
	ProtocolVersion = 1

	DefaultMaxFrame = 64 << 10   // a frame, the newline included
	MaxFrameLimit   = 1536 << 10 // the largest max_frame a verb row may set (config.import)
	EnvelopeReserve = 1 << 10    // the answer or stream envelope around a result (O-F04-353)
	MaxPayload      = DefaultMaxFrame - EnvelopeReserve

	MaxConns         = 32 // open connections per socket
	MaxConnsPerUID   = 8  // open connections per peer uid
	MaxStreamsPerUID = 4  // open streams (*.watch, log.follow) per peer uid

	IdleTimeout          = 30 * time.Second // a connection with no request and no stream
	StreamWriteTimeout   = 5 * time.Second  // a client that does not read is dropped
	ConnectTimeout       = 1 * time.Second
	DefaultAnswerTimeout = 2 * time.Second
	MaxAnswerTimeout     = 3600 * time.Second

	MaxDetailBytes = 1 << 10 // the error body's detail
	MaxID          = 1<<53 - 1
	maxVerbBytes   = 64
	readBufBytes   = 4 << 10
)
