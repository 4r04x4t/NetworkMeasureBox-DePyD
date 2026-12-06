package routerd

import (
	"bytes"
	"io"
	"os"
	"strconv"
)

// wgStateMax bounds the read: the file holds one short line.
const wgStateMax = 128

// wgPeersMax is the most peers the record reports; a larger number is not a real count.
const wgPeersMax = 999

// readWGState reads the WireGuard state line of nmb-wg (package RTFINAL) into status members;
// a missing, unreadable, oversized or malformed file gives none.
func readWGState(path string) []wgMember {
	f, err := os.Open(path) // #nosec G304 -- a fixed path under the daemon's run folder, read at most wgStateMax bytes
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, wgStateMax+1))
	if err != nil || len(b) > wgStateMax {
		return nil
	}
	return parseWGState(b)
}

// wgMember is one checked member of the WireGuard state: a state code or a count.
type wgMember struct {
	name  string
	value any
}

// parseWGState reads "state=on|off|broken port=N peers=N recent=N"; it keeps the state when it
// is one of the three codes and the peer count when it is a small number, nothing else.
func parseWGState(b []byte) []wgMember {
	line, _, _ := bytes.Cut(b, []byte{'\n'})
	var st string
	peers := int64(-1)
	for field := range bytes.FieldsSeq(line) {
		k, v, ok := bytes.Cut(field, []byte{'='})
		if !ok {
			continue
		}
		switch string(k) {
		case "state":
			if s := string(v); s == "on" || s == "off" || s == "broken" {
				st = s
			}
		case "peers":
			if n, err := strconv.ParseInt(string(v), 10, 64); err == nil && n >= 0 && n <= wgPeersMax {
				peers = n
			}
		}
	}
	if st == "" {
		return nil
	}
	out := []wgMember{{"wg_state", st}}
	if peers >= 0 {
		out = append(out, wgMember{"wg_peers", peers})
	}
	return out
}
