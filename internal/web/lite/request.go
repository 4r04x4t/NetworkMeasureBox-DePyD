package lite

import (
	"bufio"
	"errors"
	"net/netip"
	"strings"
)

// The request reader: HTTP/1.0 and 1.1, GET and HEAD, no body. It keeps what the routes use and
// nothing else. Everything is bounded: a line by the reader's buffer, the header by its count
// and its bytes. Nothing is percent-decoded: no address of this server needs it, so a "%" is
// refused like every other byte outside the allowed set.

const (
	readBuffer     = 2048 // the longest line: the request line or one header
	maxHeaderLines = 48
	maxHeaderBytes = 8192
	maxQueryParams = 4
)

var (
	errBadRequest = errors.New("bad request")
	errTooLarge   = errors.New("request header too large")
	errMethod     = errors.New("method not allowed")
)

type request struct {
	head       bool // HEAD: the answer without its body
	path       string
	query      map[string]string
	host       string
	hostSeen   bool // a Host header was read (also an empty one)
	gzip       bool
	noneMatch  string
	acceptLang string
	close      bool // the client asked for the connection to end, or speaks HTTP/1.0
}

// readRequest reads one request. io.EOF before the first byte is returned as it is (the client
// closed an idle connection).
func readRequest(br *bufio.Reader) (request, error) {
	var r request
	line, err := readLine(br)
	if err != nil {
		return r, err
	}
	total := len(line)
	if err := r.requestLine(line); err != nil {
		return r, err
	}
	for range maxHeaderLines {
		if line, err = readLine(br); err != nil {
			return r, errBadRequest
		}
		if line == "" {
			return r, nil
		}
		if total += len(line); total > maxHeaderBytes {
			return r, errTooLarge
		}
		if err := r.header(line); err != nil {
			return r, err
		}
	}
	return r, errTooLarge
}

// readLine reads one line without its end; a line longer than the buffer is refused.
func readLine(br *bufio.Reader) (string, error) {
	b, err := br.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return "", errTooLarge
	}
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(b), "\r\n"), nil
}

func (r *request) requestLine(line string) error {
	parts := strings.Split(line, " ")
	if len(parts) != 3 {
		return errBadRequest
	}
	switch parts[2] {
	case "HTTP/1.1":
	case "HTTP/1.0":
		r.close = true
	default:
		return errBadRequest
	}
	path, query, _ := strings.Cut(parts[1], "?")
	if !safePath(path) {
		return errBadRequest
	}
	r.path = path
	var ok bool
	if r.query, ok = parseQuery(query); !ok {
		return errBadRequest
	}
	switch parts[0] {
	case "GET":
	case "HEAD":
		r.head = true
	default:
		return errMethod
	}
	return nil
}

// safePath: an absolute path of letters, digits and "/", ".", "-", "_"; no "//", no "..", and no
// segment that is "." (round 2, finding e: "/./speed" or "/speed/." names a page another way).
func safePath(p string) bool {
	if !strings.HasPrefix(p, "/") || strings.Contains(p, "//") || strings.Contains(p, "..") {
		return false
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if seg == "." {
			return false
		}
	}
	return wordBytes(p, "/.-_")
}

func wordBytes(s, extra string) bool {
	for _, c := range []byte(s) {
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !letter && !strings.ContainsRune(extra, rune(c)) {
			return false
		}
	}
	return true
}

// parseQuery reads "name=value&name=value" of word characters (and "," in a value); a name
// given twice, an empty name or more than maxQueryParams parameters are refused.
func parseQuery(q string) (map[string]string, bool) {
	out := map[string]string{}
	if q == "" {
		return out, true
	}
	parts := strings.Split(q, "&")
	if len(parts) > maxQueryParams {
		return nil, false
	}
	for _, part := range parts {
		name, value, _ := strings.Cut(part, "=")
		if _, twice := out[name]; twice || name == "" || !wordBytes(name, "_") || !wordBytes(value, "_,") {
			return nil, false
		}
		out[name] = value
	}
	return out, true
}

func (r *request) header(line string) error {
	name, value, ok := strings.Cut(line, ":")
	if !ok || name == "" || strings.ContainsAny(name, " \t") {
		return errBadRequest
	}
	value = strings.TrimSpace(value)
	switch strings.ToLower(name) {
	case "host":
		if r.hostSeen { // round 2, finding d: two Host headers are refused (RFC 9112 3.2)
			return errBadRequest
		}
		r.host, r.hostSeen = value, true
	case "accept-encoding":
		r.gzip = acceptsGzip(value)
	case "if-none-match":
		r.noneMatch = value
	case "accept-language":
		r.acceptLang = value
	case "connection":
		if strings.EqualFold(value, "close") {
			r.close = true
		}
	case "content-length":
		if value != "0" {
			return errBadRequest
		}
	case "transfer-encoding":
		return errBadRequest
	}
	return nil
}

func acceptsGzip(value string) bool {
	for _, part := range strings.Split(value, ",") {
		coding, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(coding), "gzip") && !strings.Contains(strings.ReplaceAll(params, " ", ""), "q=0") {
			return true
		}
	}
	return false
}

// hostOK: the Host header names an IP address (with or without a port) or localhost. A page of
// another site that points its own name at this box (DNS rebinding) sends that name here and is
// refused, so it cannot read the box's data through a visitor's browser.
func hostOK(host string) bool {
	if host == "" {
		return false
	}
	if ap, err := netip.ParseAddrPort(host); err == nil {
		return ap.Addr().IsValid()
	}
	name := host
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		name = host[1 : len(host)-1]
	}
	if _, err := netip.ParseAddr(name); err == nil {
		return true
	}
	if h, port, ok := strings.Cut(host, ":"); ok && wordBytes(port, "") {
		host = h
	}
	return host == "localhost"
}

// matchETag reports whether an If-None-Match value names the tag (strong comparison of the
// listed tags; "*" matches).
func matchETag(header, etag string) bool {
	for _, part := range strings.Split(header, ",") {
		if p := strings.TrimSpace(part); p == etag || p == "*" {
			return true
		}
	}
	return false
}
