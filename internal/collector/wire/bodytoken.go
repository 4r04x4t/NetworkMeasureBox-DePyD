package wire

import (
	"bytes"
	"io"
)

// The token in the body (package RTHTTPS-2): a client that cannot set a request header without
// putting the token on a command line (the router's HTTPS broker, uclient-fetch --post-file) sends
// the body as one line "token=VALUE\n" and then the protocol 1 JSON. It is used only when the
// request has no Authorization header; the header stays the form of every general client.
const BodyTokenPrefix = "token="

// AppendBodyToken appends the token line and then body to dst.
func AppendBodyToken(dst []byte, token string, body []byte) []byte {
	dst = append(dst, BodyTokenPrefix...)
	dst = append(dst, token...)
	dst = append(dst, '\n')
	return append(dst, body...)
}

// ReadBodyToken reads the token line from r, at most len(prefix)+maxToken+1 bytes and never
// past the newline, so the rest of r is the JSON body. used is the bytes read. ok is false when
// the line does not start with the prefix, has no newline within the cap, or is empty.
func ReadBodyToken(r io.Reader, maxToken int) (token string, used int64, ok bool) {
	limit := len(BodyTokenPrefix) + maxToken + 1
	line := make([]byte, 0, limit)
	var one [1]byte
	for len(line) < limit {
		n, err := r.Read(one[:])
		if n == 1 {
			used++
			if one[0] == '\n' {
				v, found := bytes.CutPrefix(line, []byte(BodyTokenPrefix))
				return string(v), used, found && len(v) > 0
			}
			line = append(line, one[0])
		}
		if err != nil {
			return "", used, false
		}
	}
	return "", used, false
}
