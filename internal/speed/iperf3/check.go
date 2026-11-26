package iperf3

import (
	"nmb/internal/speed/iperf3/client"
	"nmb/internal/speed/iperf3/proto"
)

// Plausibility of a server's upload results (the upload rate is the server's count, KF-0228, so
// the count is checked against what this side really sent).
const (
	// countSlack: a server cannot read a byte this side never wrote; the 37 bytes of the cookie
	// are allowed once per stream for a server that counts them with the payload.
	countSlack = proto.CookieSize
	// The server's receiving time must lie within half and one and a half times this side's
	// window (from TEST_RUNNING to its TEST_END): the two measure the same transfer.
	minTimeShare = 0.5
	maxTimeShare = 1.5
)

// Codes of a failed check, for the record.
const (
	checkBytesOverSent = "server_bytes_over_sent"
	checkTimeOutside   = "server_time_outside_window"
)

// uploadCheck returns the check an upload's server results fail, or "".
func uploadCheck(m client.Measurement) string {
	if m.Reverse {
		return ""
	}
	ids := proto.StreamIDs(m.Streams)
	for _, s := range m.Server.Streams {
		i := indexOf(ids, s.ID)
		if i < 0 || i >= len(m.PerStream) || s.Bytes > m.PerStream[i]+countSlack {
			return checkBytesOverSent
		}
	}
	if !serverTimed(m) || m.Window <= 0 {
		return ""
	}
	_, secs := receiverSide(m)
	w := m.Window.Seconds()
	if secs < minTimeShare*w || secs > maxTimeShare*w {
		return checkTimeOutside
	}
	return ""
}

func serverTimed(m client.Measurement) bool {
	for _, s := range m.Server.Streams {
		if !s.HasTimes {
			return false
		}
	}
	return len(m.Server.Streams) > 0
}

func indexOf(ids []int, id int) int {
	for i, v := range ids {
		if v == id {
			return i
		}
	}
	return -1
}
